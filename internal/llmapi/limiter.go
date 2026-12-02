package llmapi

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	authFailLimit  = 20          // failed keys per client per window before 429
	authFailWindow = time.Minute // fixed window
	authLimiterMax = 1024        // clients tracked at once
)

// authLimiter counts failed API keys per client in fixed windows, bounded in memory.
type authLimiter struct {
	now     func() time.Time
	mu      sync.Mutex
	clients map[string]*failWindow
}

type failWindow struct {
	start time.Time
	count int
}

func newAuthLimiter(now func() time.Time) *authLimiter {
	return &authLimiter{now: now, clients: map[string]*failWindow{}}
}

// blocked reports whether key already used up its failures in the current window.
func (l *authLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.clients[key]
	return w != nil && l.now().Sub(w.start) < authFailWindow && w.count >= authFailLimit
}

// fail records one failed key for key.
func (l *authLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if w := l.clients[key]; w != nil && now.Sub(w.start) < authFailWindow {
		w.count++
		return
	}
	if _, ok := l.clients[key]; !ok && len(l.clients) >= authLimiterMax {
		l.pruneLocked(now)
	}
	l.clients[key] = &failWindow{start: now, count: 1}
}

// pruneLocked drops expired windows, and the oldest one when every window is still live.
func (l *authLimiter) pruneLocked(now time.Time) {
	var oldest string
	for k, w := range l.clients {
		if now.Sub(w.start) >= authFailWindow {
			delete(l.clients, k)
		} else if oldest == "" || w.start.Before(l.clients[oldest].start) {
			oldest = k
		}
	}
	if len(l.clients) >= authLimiterMax {
		delete(l.clients, oldest)
	}
}

func (l *authLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.clients)
}

// clientKey names the client a failed key is charged to. Headers set by a local reverse proxy
// (cloudflared, tailscale serve) are trusted only on connections from loopback, where that
// proxy runs; otherwise every client behind it would share one limit (R2).
func clientKey(r *http.Request, access string) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if parsed := net.ParseIP(ip); parsed == nil || !parsed.IsLoopback() {
		return ip
	}
	switch access {
	case accessCloudflare:
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			return v
		}
	case accessTailnet:
		if v := strings.TrimSpace(r.Header.Get("Tailscale-User-Login")); v != "" {
			return v
		}
		if v := r.Header.Values("X-Forwarded-For"); len(v) > 0 {
			hops := strings.Split(v[len(v)-1], ",")
			if last := strings.TrimSpace(hops[len(hops)-1]); last != "" {
				return last
			}
		}
	}
	return ip
}
