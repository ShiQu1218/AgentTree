// Package cloudflare links peers through Cloudflare Tunnel.
//
// Every computer publishes its daemon on its own hostname behind Cloudflare
// Access. A peer proves itself to Access with its own service token; Access
// passes a signed token to the daemon, which accepts it only when it names a
// listed peer. Cloudflare terminates TLS, so it can read this traffic.
package cloudflare

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	FileName      = "cloudflare.json"
	DefaultListen = "127.0.0.1:7718"

	// TokenHeader is where Access puts the signed token it issues.
	TokenHeader = "Cf-Access-Jwt-Assertion"

	clientIDHeader     = "Cf-Access-Client-Id"
	clientSecretHeader = "Cf-Access-Client-Secret"
	// Cloudflare stops waiting for a reply after 100 seconds.
	headerTimeout = 110 * time.Second
	maxFileBytes  = 1 << 20
	certsPath     = "/cdn-cgi/access/certs"
)

var (
	teamPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.cloudflareaccess\.com$`)
	hostPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// Credentials travel in headers, so they must be visible ASCII without spaces.
	credentialPattern = regexp.MustCompile(`^[!-~]{1,256}$`)
	machinePattern    = regexp.MustCompile(`^[!-~]{1,64}$`)
)

// Peer is another computer reached through Cloudflare.
type Peer struct {
	Machine  string `json:"machine"`  // its AgentTree machine ID
	Name     string `json:"name"`     // shown on the canvas; default: Hostname
	Hostname string `json:"hostname"` // its public hostname
	ClientID string `json:"clientId"` // the Client ID of its service token
}

// Config is the content of cloudflare.json in the data folder.
type Config struct {
	TeamDomain   string `json:"teamDomain"` // <team>.cloudflareaccess.com
	Audience     string `json:"audience"`   // AUD tag of the Access application protecting Hostname
	Hostname     string `json:"hostname"`   // this computer's public hostname
	Listen       string `json:"listen"`     // loopback address cloudflared forwards to; default DefaultListen
	ClientID     string `json:"clientId"`   // this computer's own service token
	ClientSecret string `json:"clientSecret"`
	// WithoutTailscale makes this computer use Cloudflare only, with a generated machine ID.
	WithoutTailscale bool   `json:"withoutTailscale"`
	Peers            []Peer `json:"peers"`

	// Transport replaces Cloudflare in tests; see Fake.
	Transport http.RoundTripper `json:"-"`
}

// Load reads cloudflare.json. A missing file returns nil: Cloudflare is not used.
func Load(dir string) (*Config, error) {
	path := filepath.Join(dir, FileName)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	// The file holds a secret. Windows keeps the data folder private through its ACL instead.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s holds a secret but other users can read it; run chmod 600 on it", FileName)
	}
	if info.Size() > maxFileBytes {
		return nil, fmt.Errorf("%s is too large", FileName)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", FileName, err)
	}
	if err := c.normalize(); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	return &c, nil
}

// Save validates cfg and writes cloudflare.json atomically with 0600 permissions.
func Save(dir string, cfg Config) error {
	cfg.Peers = slices.Clone(cfg.Peers)
	if err := cfg.normalize(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create data folder: %w", err)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, FileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Remove deletes cloudflare.json if it exists.
func Remove(dir string) error {
	err := os.Remove(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// normalize validates the configuration and fills in defaults.
func (c *Config) normalize() error {
	c.TeamDomain = strings.ToLower(c.TeamDomain)
	c.Hostname = strings.ToLower(c.Hostname)
	if !teamPattern.MatchString(c.TeamDomain) {
		return errors.New(`"teamDomain" must look like yourteam.cloudflareaccess.com`)
	}
	if !credentialPattern.MatchString(c.Audience) {
		return errors.New(`"audience" must be the AUD tag of this computer's Access application`)
	}
	if !validHost(c.Hostname) {
		return errors.New(`"hostname" must be this computer's public hostname, without https://`)
	}
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	// Anything but loopback would let the network reach the daemon around Cloudflare.
	if addr, err := netip.ParseAddrPort(c.Listen); err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return errors.New(`"listen" must be a loopback address such as ` + DefaultListen)
	}
	if !credentialPattern.MatchString(c.ClientID) || !credentialPattern.MatchString(c.ClientSecret) {
		return errors.New(`"clientId" and "clientSecret" must be this computer's own service token`)
	}
	seen := map[string]bool{"host:" + c.Hostname: true, "client:" + c.ClientID: true}
	for i := range c.Peers {
		p := &c.Peers[i]
		p.Hostname = strings.ToLower(p.Hostname)
		if p.Name == "" {
			p.Name = p.Hostname
		}
		if !machinePattern.MatchString(p.Machine) || !validHost(p.Hostname) || !credentialPattern.MatchString(p.ClientID) || len(p.Name) > 64 {
			return fmt.Errorf(`peer %d needs a valid "machine", "hostname" and "clientId"`, i+1)
		}
		// A shared service token or hostname would let one computer pass for another.
		for _, key := range []string{"machine:" + p.Machine, "host:" + p.Hostname, "client:" + p.ClientID} {
			if seen[key] {
				return fmt.Errorf("peer %d repeats a machine, hostname or clientId; each computer needs its own", i+1)
			}
			seen[key] = true
		}
	}
	return nil
}

func validHost(h string) bool { return len(h) <= 253 && hostPattern.MatchString(h) }

// Link is a validated configuration in use.
type Link struct {
	cfg      Config
	verifier *verifier
	base     http.RoundTripper
	machines map[string]string // service token Client ID -> machine ID
	hosts    map[string]bool   // peer hostnames
}

// New validates cfg and prepares it for use.
func New(cfg Config) (*Link, error) {
	cfg.Peers = slices.Clone(cfg.Peers) // normalize must not change the caller's list
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	l := &Link{cfg: cfg, base: cfg.Transport, machines: map[string]string{}, hosts: map[string]bool{}}
	for _, p := range cfg.Peers {
		l.machines[p.ClientID] = p.Machine
		l.hosts[p.Hostname] = true
	}
	l.verifier = newVerifier("https://"+cfg.TeamDomain, cfg.Audience, "https://"+cfg.TeamDomain+certsPath, cfg.Transport)
	if l.base == nil {
		l.base = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
			IdleConnTimeout:       time.Minute,
			// HTTP/1.1 only: terminal and screen streams are WebSocket upgrades.
			TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
		}
	}
	return l, nil
}

func (l *Link) Hostname() string { return l.cfg.Hostname }

// WithoutTailscale reports that this computer uses Cloudflare only.
func (l *Link) WithoutTailscale() bool { return l.cfg.WithoutTailscale }
func (l *Link) Listen() string         { return l.cfg.Listen }
func (l *Link) Peers() []Peer          { return append([]Peer(nil), l.cfg.Peers...) }

// Caller returns the machine ID of the listed peer that an Access token was issued to.
func (l *Link) Caller(token string) (machine string, ok bool) {
	clientID, err := l.verifier.verify(token)
	if err != nil {
		return "", false
	}
	machine, ok = l.machines[clientID]
	return machine, ok
}

// RoundTrip sends a request to a listed peer with this computer's service token.
// The secret goes nowhere else: any other address is refused.
func (l *Link) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || !l.hosts[r.URL.Host] {
		return nil, fmt.Errorf("cloudflare: %q is not a listed peer", r.URL.Host)
	}
	out := r.Clone(r.Context())
	// Nothing a caller supplied may stand in for this computer's identity at Access.
	for _, h := range []string{TokenHeader, "Cf-Access-Token", "Cookie"} {
		out.Header.Del(h)
	}
	out.Header.Set(clientIDHeader, l.cfg.ClientID)
	out.Header.Set(clientSecretHeader, l.cfg.ClientSecret)
	return l.base.RoundTrip(out)
}

// Client returns an HTTP client for peers. It never follows a redirect: Access
// answers a refused request with one, and that is not a peer's reply.
func (l *Link) Client() *http.Client {
	return &http.Client{Transport: l, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
