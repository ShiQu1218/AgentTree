// Package tunnel turns published loopback endpoints into revocable HTTP capabilities.
package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

const authorization = "AgentTree-Tunnel-Authorization"
const ProviderPrefix = "/api/v1/local/tunnel/"

var transport = &http.Transport{
	Proxy:                 nil,
	DialContext:           dialLocal,
	ResponseHeaderTimeout: 10 * time.Minute, // remote LLM prefill can be slow before the first header
	IdleConnTimeout:       time.Minute,
}

func dialLocal(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dialer := &net.Dialer{}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if host == "localhost" {
		// Pin both localhost addresses so DNS cannot redirect the tunnel elsewhere.
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
		if err == nil {
			return conn, nil
		}
		address = net.JoinHostPort("::1", port)
	}
	return dialer.DialContext(ctx, network, address)
}

type provider struct {
	node, target string
	ctx          context.Context
	cancel       context.CancelFunc
}
type consumer struct {
	to, port    string
	ref         graph.Ref
	machine, id string
}
type consumerEntry struct {
	consumer
	ctx    context.Context
	cancel context.CancelFunc
}

type Manager struct {
	self, loopback string
	store          *store.Store
	changes        <-chan store.Change
	stopChanges    func()
	forward        func(string) (http.Handler, bool)
	mu             sync.Mutex
	providers      map[string]provider
	consumers      map[string]consumerEntry
	// LocalMCP is wired by the daemon and still passes through its loopback auth middleware.
	LocalMCP http.Handler
	// ProviderKey, set by the daemon from LoadKey, makes provider IDs survive restarts.
	ProviderKey []byte
}

func New(self string, st *store.Store, loopback string, forward func(string) (http.Handler, bool)) *Manager {
	changes, stop := st.Subscribe()
	return &Manager{self: self, store: st, changes: changes, stopChanges: stop, loopback: loopback, forward: forward, providers: map[string]provider{}, consumers: map[string]consumerEntry{}}
}

// Run revokes removed wires even when no new delivery or HTTP request follows.
func (m *Manager) Run(ctx context.Context) {
	// A separate wake stream leaves revocations queued for delivery and HTTP checks under the same lock.
	changes, stop := m.store.Subscribe()
	m.mu.Lock()
	m.reconcile()
	m.mu.Unlock()
	defer func() { stop() }()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stopChanges()
		for id, p := range m.providers {
			p.cancel()
			delete(m.providers, id)
		}
		for id, c := range m.consumers {
			c.cancel()
			delete(m.consumers, id)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changes:
			if !ok {
				stop()
				changes, stop = m.store.Subscribe()
			}
			m.mu.Lock()
			m.reconcile()
			m.mu.Unlock()
		}
	}
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// rewrite preserves arbitrary JSON numbers and visits markers inside objects and arrays.
func rewrite(raw json.RawMessage, marker func(json.RawMessage) any) json.RawMessage {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil && object != nil {
		if v, ok := object["$tunnel"]; ok {
			out, _ := json.Marshal(marker(v))
			return out
		}
		for k, v := range object {
			object[k] = rewrite(v, marker)
		}
		out, _ := json.Marshal(object)
		return out
	}
	var array []json.RawMessage
	if json.Unmarshal(raw, &array) == nil && array != nil {
		for i, v := range array {
			array[i] = rewrite(v, marker)
		}
		out, _ := json.Marshal(array)
		return out
	}
	return raw
}

// Publish runs before states become visible to local subscribers or peers.
func (m *Manager) Publish(node string, outputs map[string]resolve.Output) map[string]resolve.Output {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := map[string]bool{}
	result := make(map[string]resolve.Output, len(outputs))
	for port, out := range outputs {
		out.Value = rewrite(out.Value, func(raw json.RawMessage) any {
			var target string
			if json.Unmarshal(raw, &target) != nil || LocalURL(target) == nil {
				log.Printf("tunnel: node %s: dropped target; use http://127.0.0.1:<port> or http://localhost:<port> with a safe path", node)
				return nil
			}
			id := ""
			for key, p := range m.providers {
				if p.node == node && p.target == target {
					id = key
					break
				}
			}
			if id == "" {
				id = m.providerID(node, target)
				ctx, cancel := context.WithCancel(context.Background())
				m.providers[id] = provider{node, target, ctx, cancel}
			}
			keep[id] = true
			return map[string]any{"$tunnel": map[string]string{"machine": m.self, "id": id}}
		})
		if string(out.Value) != "null" {
			result[port] = out
		}
	}
	for id, p := range m.providers {
		if p.node == node && !keep[id] {
			p.cancel()
			delete(m.providers, id)
		}
	}
	return result
}

func (m *Manager) reconcile() {
	nodes := m.store.List()
drain:
	for {
		select {
		case change, ok := <-m.changes:
			if !ok {
				for id, c := range m.consumers {
					c.cancel()
					delete(m.consumers, id)
				}
				m.stopChanges()
				m.changes, m.stopChanges = m.store.Subscribe()
				continue
			}
			for id, c := range m.consumers {
				if c.to == change.Node.ID && !wired(c.consumer, change.Node) {
					c.cancel()
					delete(m.consumers, id)
				}
			}
		default:
			break drain
		}
	}
	for id, c := range m.consumers {
		keep := false
		for _, n := range nodes {
			if wired(c.consumer, n) {
				keep = true
				break
			}
		}
		if !keep {
			c.cancel()
			delete(m.consumers, id)
		}
	}
}

func wired(c consumer, n graph.Node) bool {
	if c.to != n.ID {
		return false
	}
	for _, ref := range n.Inputs[c.port] {
		if ref == c.ref {
			return true
		}
	}
	return false
}

func (m *Manager) Deliver(d resolve.Delivery) json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reconcile()
	return rewrite(d.Value, func(raw json.RawMessage) any {
		var p struct{ Machine, ID string }
		if json.Unmarshal(raw, &p) != nil || p.Machine != d.Ref.Machine || !validID(p.ID) {
			return nil
		}
		if p.Machine == m.self {
			if target, ok := m.providers[p.ID]; ok {
				return target.target
			}
			return nil
		}
		c := consumer{d.To, d.Port.Name, d.Ref, p.Machine, p.ID}
		for id, old := range m.consumers {
			if old.consumer == c {
				return m.loopback + "/t/" + id
			}
		}
		id := newID()
		ctx, cancel := context.WithCancel(context.Background())
		m.consumers[id] = consumerEntry{c, ctx, cancel}
		return m.loopback + "/t/" + id
	})
}

func validID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && strings.ToLower(id) == id
}

// SafePath rejects dot segments, control characters and embedded URLs, including
// nested escapes, so upstream frameworks cannot decode traversal again.
func SafePath(path string) bool {
	for depth := 0; depth < 4; depth++ {
		if strings.ContainsAny(path, "\\\x00\r\n") {
			return false
		}
		for _, part := range strings.Split(path, "/") {
			if part == "." || part == ".." {
				return false
			}
		}
		if strings.Contains(path, "://") {
			return false
		}
		decoded, err := url.PathUnescape(path)
		if err != nil {
			return false
		}
		if decoded == path {
			return true
		}
		path = decoded
	}
	// Reject excessive escaping instead of doing unbounded decoding work.
	return false
}

// LocalURL parses an http URL on 127.0.0.1 or localhost with a safe path; nil otherwise.
func LocalURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" || !SafePath(u.Path) {
		return nil
	}
	if u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
		return nil
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil
	}
	return u
}

func route(w http.ResponseWriter, r *http.Request, prefix string) (string, string, bool) {
	if r.URL.IsAbs() || r.URL.Host != "" || !SafePath(r.URL.Path) {
		http.Error(w, "Invalid tunnel path.", 400)
		return "", "", false
	}
	id, suffix, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if !strings.HasPrefix(r.URL.Path, prefix) || !validID(id) {
		http.NotFound(w, r)
		return "", "", false
	}
	return id, "/" + suffix, true
}

// Consumer is mounted only on the loopback listener, after checking Host and Origin.
func (m *Manager) Consumer(w http.ResponseWriter, r *http.Request) {
	id, suffix, ok := route(w, r, "/t/")
	if !ok {
		return
	}
	m.mu.Lock()
	m.reconcile()
	c, found := m.consumers[id]
	m.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	h, online := m.forward(c.machine)
	if !online {
		http.Error(w, "The provider computer is offline.", http.StatusBadGateway)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	defer cancel()
	out := r.Clone(ctx)
	out.Header = r.Header.Clone()
	out.URL.Path = ProviderPrefix + c.id + suffix
	out.URL.RawPath = ""
	engineAuth := out.Header.Get("Authorization")
	for _, key := range []string{"Cookie", "Authorization", authorization, "Origin", "Sec-Fetch-Site", "Proxy-Authorization"} {
		out.Header.Del(key)
	}
	if engineAuth != "" {
		out.Header.Set(authorization, engineAuth)
	}
	h.ServeHTTP(w, out)
}

// Provider is mounted behind the daemon's ordinary authentication middleware.
func (m *Manager) Provider(w http.ResponseWriter, r *http.Request) {
	id, suffix, ok := route(w, r, ProviderPrefix)
	if !ok {
		return
	}
	m.mu.Lock()
	p, found := m.providers[id]
	m.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	target := LocalURL(p.target)
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	defer cancel()
	// Only this exact built-in target may dispatch back through daemon authentication.
	if m.LocalMCP != nil && p.target == m.loopback+"/api/v1/local/mcp" {
		out := r.Clone(ctx)
		out.URL.Path = "/api/v1/local/mcp" + suffix
		out.URL.RawPath = ""
		out.Host = target.Host
		out.Header = r.Header.Clone()
		for _, key := range []string{"Cookie", "Authorization", authorization, "Proxy-Authorization", "Origin", "Sec-Fetch-Site"} {
			out.Header.Del(key)
		}
		m.LocalMCP.ServeHTTP(w, out)
		return
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport, FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Set-Cookie")
			res.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
			res.Header.Set("Referrer-Policy", "no-referrer")
			res.Header.Set("X-Content-Type-Options", "nosniff")
			res.Header.Set("Cache-Control", "no-store")
			return nil
		},
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path = suffix
			pr.Out.URL.RawPath = ""
			pr.SetURL(target)
			pr.Out.Host = target.Host
			engineAuth := pr.In.Header.Get(authorization)
			for _, key := range []string{"Cookie", "Authorization", authorization, "Proxy-Authorization", "Origin", "Sec-Fetch-Site"} {
				pr.Out.Header.Del(key)
			}
			if engineAuth != "" {
				pr.Out.Header.Set("Authorization", engineAuth)
			}
		},
	}
	proxy.ServeHTTP(w, r.Clone(ctx))
}
