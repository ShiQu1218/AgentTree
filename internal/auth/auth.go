// Package auth decides which requests may reach the API.
//
// Loopback requests prove themselves with a secret token. Tailnet requests are
// accepted when Tailscale says the caller belongs to the same user as this machine.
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
)

type Mode int

type modeKey struct{}

// IsLoopback reports the authenticated listener, never a forwarded address or header.
func IsLoopback(r *http.Request) bool {
	mode, ok := r.Context().Value(modeKey{}).(Mode)
	return ok && mode == Loopback
}

const (
	Loopback Mode = iota
	Tailnet
)

const (
	CookieName = "agenttree_token"

	tokenFile    = "token"
	tokenBytes   = 32
	whoIsTTL     = 60 * time.Second
	whoIsMaxSize = 1024
)

type Config struct {
	Mode     Mode
	Hosts    func() []string // accepted Host header values, including the port
	Token    string          // Loopback only
	Source   tailnet.Source  // Tailnet only
	SelfUser func() int64    // Tailnet only
	SelfIP   func() string   // Tailnet only: this machine's own Tailscale address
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
			default:
				Error(w, http.StatusForbidden, "identity", "Access denied.")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), modeKey{}, c.Mode)))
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
	now := time.Now()
	c.mu.Lock()
	entry, ok := c.entries[ip]
	c.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry.user == self
	}
	user, err := cfg.Source.WhoIs(r.Context(), ip)
	if err != nil {
		return false // failures are not cached, so a device is accepted as soon as Tailscale knows it
	}
	c.mu.Lock()
	if len(c.entries) >= whoIsMaxSize {
		clear(c.entries)
	}
	c.entries[ip] = whoIsEntry{user: user, expires: now.Add(whoIsTTL)}
	c.mu.Unlock()
	return user == self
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
