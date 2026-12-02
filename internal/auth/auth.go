// Package auth decides which requests may reach the API.
//
// Loopback requests prove themselves with a secret token. Tailnet requests are
// accepted when Tailscale says the caller belongs to the same user as this machine.
// Cloudflare requests are accepted when Cloudflare Access signed them for a listed peer.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"golang.org/x/sync/singleflight"
)

type Mode int

type modeKey struct{}
type peerKey struct{}

// IsLoopback reports the authenticated listener, never a forwarded address or header.
func IsLoopback(r *http.Request) bool { return IsLoopbackContext(r.Context()) }

// IsLoopbackContext is IsLoopback for code that only holds the request's context.
func IsLoopbackContext(ctx context.Context) bool {
	mode, ok := ctx.Value(modeKey{}).(Mode)
	return ok && mode == Loopback
}

// CloudflarePeer returns the machine ID of the peer Cloudflare Access authenticated,
// and whether the request arrived on the Cloudflare listener at all.
func CloudflarePeer(r *http.Request) (machine string, ok bool) {
	if mode, _ := r.Context().Value(modeKey{}).(Mode); mode != Cloudflare {
		return "", false
	}
	machine, _ = r.Context().Value(peerKey{}).(string)
	return machine, true
}

const (
	Loopback Mode = iota
	Tailnet
	Cloudflare
)

// accessTokenHeader carries the token Cloudflare Access signs for a request it let through.
const accessTokenHeader = "Cf-Access-Jwt-Assertion"

const (
	CookieName = "agenttree_token"

	tokenFile    = "token"
	tokenBytes   = 32
	whoIsTTL     = 60 * time.Second
	whoIsMaxSize = 1024
)

// whoIsFailureTTL is how long a failed lookup is remembered, so a burst of
// requests from an unknown or unreachable address starts one tailscale process,
// not one per request. Short, so a new device is accepted soon after it joins.
// A variable only so tests can shorten it.
var whoIsFailureTTL = 2 * time.Second

type Config struct {
	Mode     Mode
	Hosts    func() []string // accepted Host header values, including the port
	Token    string          // Loopback only
	Source   tailnet.Source  // Tailnet only
	SelfUser func() int64    // Tailnet only
	SelfIP   func() string   // Tailnet only: this machine's own Tailscale address
	// Cloudflare only: the listed peer's machine ID a Cloudflare Access token was issued to.
	Peer func(token string) (machine string, ok bool)
}

// Error writes the JSON error body used by every API response.
func Error(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func Middleware(c Config) func(http.Handler) http.Handler {
	identities := &whoIsCache{entries: map[string]whoIsEntry{}}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A page on another site can make the browser resolve its own name to this
			// address (DNS rebinding); the Host header still names that site.
			if !slices.Contains(c.Hosts(), r.Host) {
				Error(w, http.StatusForbidden, "host", "This address is not accepted.")
				return
			}
			// Upgrades (WebSockets) get the same origin check as writes.
			if (!safeMethod(r.Method) || len(r.Header.Values("Upgrade")) > 0) && !CheckOrigin(w, r) {
				return
			}
			ctx := r.Context()
			switch c.Mode {
			case Loopback:
				if r.Method == http.MethodGet && r.URL.Path == "/" && r.URL.Query().Has("token") {
					exchange(w, r, c.Token)
					return
				}
				// MCP grants are capabilities checked by the MCP handler, never canvas credentials.
				grant, mcpGrant := strings.CutPrefix(r.URL.Path, "/api/v1/local/mcp/")
				mcpGrant = mcpGrant && len(grant) == 64 && strings.Trim(grant, "0123456789abcdef") == ""
				if mcpGrant && !CheckOrigin(w, r) {
					return
				}
				if !mcpGrant && !tokenMatches(c.Token, presented(r)) {
					if r.URL.Path == "/api/v1/local/mcp" || strings.HasPrefix(r.URL.Path, "/api/v1/local/mcp/") {
						http.NotFound(w, r)
						return
					}
					Error(w, http.StatusUnauthorized, "token", "Open AgentTree with the agenttree open command.")
					return
				}
			case Tailnet:
				if !identities.sameUser(r, c) {
					Error(w, http.StatusForbidden, "identity", "This device does not belong to the same Tailscale user.")
					return
				}
			case Cloudflare:
				// cloudflared connects from loopback, and so can any local program:
				// only the signed token says who is calling.
				tokens := r.Header.Values(accessTokenHeader)
				machine, ok := "", false
				if c.Peer != nil && len(tokens) == 1 {
					machine, ok = c.Peer(tokens[0])
				}
				if !ok || machine == "" {
					Error(w, http.StatusForbidden, "identity", "This request is not from a listed Cloudflare peer.")
					return
				}
				// The token stays valid until it expires. Nothing behind this point,
				// such as a program a tunnel forwards to, may get a copy to replay.
				for _, h := range []string{accessTokenHeader, "Cf-Access-Token", "Cookie"} {
					r.Header.Del(h)
				}
				ctx = context.WithValue(ctx, peerKey{}, machine)
			default:
				Error(w, http.StatusForbidden, "identity", "Access denied.")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, modeKey{}, c.Mode)))
		})
	}
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func crossSite(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		return true
	}
	return r.Header.Get("Sec-Fetch-Site") == "cross-site"
}

// CheckOrigin applies the same origin policy to upgrades as to API writes.
func CheckOrigin(w http.ResponseWriter, r *http.Request) bool {
	if crossSite(r) {
		Error(w, http.StatusForbidden, "origin", "Requests from other sites are not accepted.")
		return false
	}
	return true
}

func presented(r *http.Request) string {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return bearer
	}
	if c, err := r.Cookie(CookieName); err == nil {
		return c.Value
	}
	return ""
}

func tokenMatches(want, got string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

func exchange(w http.ResponseWriter, r *http.Request, token string) {
	if !tokenMatches(token, r.URL.Query().Get("token")) {
		Error(w, http.StatusUnauthorized, "token", "Open AgentTree with the agenttree open command.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	// Redirect so the token does not stay in the address bar or history.
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type whoIsEntry struct {
	user    int64
	expires time.Time
}

type whoIsCache struct {
	mu      sync.Mutex
	entries map[string]whoIsEntry
	flight  singleflight.Group // one lookup per address at a time
}

func (c *whoIsCache) sameUser(r *http.Request, cfg Config) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || cfg.Source == nil || cfg.SelfUser == nil {
		return false
	}
	// A connection from this machine's own Tailscale address is a local program,
	// possibly another account's. Tailscale would report it as this user, so it
	// must use the loopback address and its token instead.
	if cfg.SelfIP != nil && ip == cfg.SelfIP() {
		return false
	}
	self := cfg.SelfUser()
	if self == 0 {
		return false
	}
	return c.lookup(r.Context(), cfg.Source, ip) == self
}

// lookup returns the Tailscale user behind ip, or 0 when it is unknown.
func (c *whoIsCache) lookup(ctx context.Context, source tailnet.Source, ip string) int64 {
	if user, ok := c.cached(ip); ok {
		return user
	}
	v, _, _ := c.flight.Do(ip, func() (any, error) {
		// A request that joined this lookup may still be waiting after the first
		// caller leaves, so the lookup must outlive that caller's request.
		// The CLI applies its own timeout.
		user, err := source.WhoIs(context.WithoutCancel(ctx), ip)
		ttl := whoIsTTL
		if err != nil {
			user, ttl = 0, whoIsFailureTTL // 0 never matches: SelfUser 0 is rejected above
		}
		c.mu.Lock()
		if len(c.entries) >= whoIsMaxSize {
			clear(c.entries)
		}
		c.entries[ip] = whoIsEntry{user: user, expires: time.Now().Add(ttl)}
		c.mu.Unlock()
		return user, nil
	})
	return v.(int64)
}

func (c *whoIsCache) cached(ip string) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[ip]
	if !ok || !time.Now().Before(entry.expires) {
		return 0, false
	}
	return entry.user, true
}

// LoadOrCreateToken returns the loopback token stored in dir, creating it on first use.
func LoadOrCreateToken(dir string) (string, error) {
	path := filepath.Join(dir, tokenFile)
	if raw, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(raw)); len(token) == tokenBytes*2 {
			return token, nil
		}
	}
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	token := hex.EncodeToString(b)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create data folder: %w", err)
	}
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		return "", fmt.Errorf("write token: %w", err)
	}
	return token, nil
}
