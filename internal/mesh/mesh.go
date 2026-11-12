// Package mesh finds the other AgentTree daemons of the same Tailscale user,
// relays their events and forwards writes to them.
package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

const (
	defaultPoll      = 5 * time.Second
	defaultIdle      = 45 * time.Second
	probeTimeout     = 2 * time.Second
	headerTimeout    = 5 * time.Second
	saveInterval     = time.Second
	subscriberBuffer = 256
	maxInfoBytes     = 64 << 10
)

type Config struct {
	Source   tailnet.Source
	Port     int
	Protocol int
	CacheDir string
	Poll     time.Duration                    // default 5s
	Idle     time.Duration                    // default 45s
	BaseURL  func(m tailnet.Machine) string   // default "http://<IP>:<Port>"
	Client   *http.Client                     // default: 2s dial timeout, no overall timeout
	Log      func(format string, args ...any) // default log.Printf
}

// peerNode carries browser-only secret presence without adding it to stored graph nodes.
type peerNode struct {
	graph.Node
	SecretSet []string `json:"secretSet,omitempty"`
}

func (n peerNode) Clone() peerNode {
	n.Node = n.Node.Clone()
	n.SecretSet = append([]string(nil), n.SecretSet...)
	return n
}

type peer struct {
	machine     server.Machine
	address     tailnet.Machine // where to reach it; set while Tailscale lists it
	nodes       map[string]peerNode
	types       json.RawMessage            // the peer's node types, passed on as received
	states      map[string]json.RawMessage // live node states; never cached on disk
	hasSnapshot bool
	stop        context.CancelFunc // non-nil while a stream is running
	withMetrics bool               // whether the running stream asked for load readings
}

type Mesh struct {
	cfg Config

	mu               sync.Mutex
	ctx              context.Context // set by Run
	peers            map[string]*peer
	subs             map[chan event.Event]bool // true: the subscriber wants load readings
	notPeer          map[string]bool           // devices already reported as not running AgentTree
	dirty            bool
	lastSaved        time.Time
	forwardTransport http.RoundTripper
}

func New(c Config) *Mesh {
	defaultClient := c.Client == nil
	if c.Poll <= 0 {
		c.Poll = defaultPoll
	}
	if c.Idle <= 0 {
		c.Idle = defaultIdle
	}
	if c.BaseURL == nil {
		port := c.Port
		c.BaseURL = func(m tailnet.Machine) string {
			return fmt.Sprintf("http://%s", net.JoinHostPort(m.IP, fmt.Sprint(port)))
		}
	}
	if c.Client == nil {
		c.Client = &http.Client{Transport: &http.Transport{
			Proxy:                 nil, // tailnet addresses must never go through a system proxy
			DialContext:           (&net.Dialer{Timeout: probeTimeout}).DialContext,
			ResponseHeaderTimeout: headerTimeout,
		}}
	}
	if c.Log == nil {
		c.Log = log.Printf
	}
	m := &Mesh{cfg: c, peers: map[string]*peer{}, subs: map[chan event.Event]bool{}, notPeer: map[string]bool{}}
	m.forwardTransport = c.Client.Transport
	if t, ok := c.Client.Transport.(*http.Transport); ok {
		forward := t.Clone()
		if defaultClient {
			forward.DialContext = (&net.Dialer{Timeout: 30 * time.Second}).DialContext
		}
		forward.ResponseHeaderTimeout = 30 * time.Second
		m.forwardTransport = forward
	}
	m.loadCache()
	return m
}

// Run polls Tailscale until ctx ends, then stops every stream and saves the cache.
func (m *Mesh) Run(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	ticker := time.NewTicker(m.cfg.Poll)
	defer ticker.Stop()
	for {
		m.poll(ctx)
		m.mu.Lock()
		if m.dirty && time.Since(m.lastSaved) >= saveInterval {
			m.saveCache()
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			m.mu.Lock()
			for _, p := range m.peers {
				m.stopStream(p)
			}
			if m.dirty {
				m.saveCache()
			}
			m.mu.Unlock()
			return
		case <-ticker.C:
		}
	}
}

func (m *Mesh) poll(ctx context.Context) {
	st, err := m.cfg.Source.Status(ctx)
	if ctx.Err() != nil {
		return
	}
	var candidates []tailnet.Machine
	onTailnet := map[string]bool{} // every device of this user, switched on or not
	if err == nil {
		for _, p := range st.Peers {
			if p.UserID != st.Self.UserID || p.ID == st.Self.ID {
				continue
			}
			onTailnet[p.ID] = true
			if p.Online && p.IP != "" {
				candidates = append(candidates, p)
			}
		}
	}
	found := m.probeAll(ctx, candidates)
	if ctx.Err() != nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	listed := map[string]bool{}
	for _, c := range candidates {
		listed[c.ID] = true
		res := found[c.ID]
		if res.err != nil {
			if !m.notPeer[c.ID] {
				m.notPeer[c.ID] = true
				m.cfg.Log("mesh: %s (%s) is not answering as an AgentTree peer: %v", c.Name, c.ID, res.err)
			}
			continue
		}
		delete(m.notPeer, c.ID)
		p := m.peers[c.ID]
		if p == nil {
			p = &peer{}
			m.peers[c.ID] = p
		}
		state := server.StateOnline
		if res.info.Protocol != m.cfg.Protocol {
			state = server.StateIncompatible
		}
		next := server.Machine{ID: c.ID, Name: c.Name, DNSName: c.DNSName, OS: c.OS, State: state, Version: res.info.Version, Protocol: res.info.Protocol}
		if p.machine != next {
			p.machine, changed = next, true
		}
		p.address = c
	}
	for id := range m.notPeer {
		if !listed[id] {
			delete(m.notPeer, id)
		}
	}
	for id, p := range m.peers {
		if listed[id] && !m.notPeer[id] {
			continue
		}
		m.stopStream(p)
		switch {
		case !p.hasSnapshot, err == nil && !onTailnet[id]:
			// Nothing worth showing, or the device was removed from the tailnet
			// and would otherwise stay on the canvas forever.
			delete(m.peers, id)
			changed = true
		case p.machine.State != server.StateOffline:
			p.machine.State, changed = server.StateOffline, true
		}
	}
	if changed {
		m.dirty = true
		m.emit(event.New("machines", m.machinesLocked()))
	}
	m.ensureStreams()
}

type probeResult struct {
	info server.Info
	err  error
}

func (m *Mesh) probeAll(ctx context.Context, candidates []tailnet.Machine) map[string]probeResult {
	results := make(map[string]probeResult, len(candidates))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range candidates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := m.probe(ctx, c)
			mu.Lock()
			results[c.ID] = probeResult{info: info, err: err}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results
}

func (m *Mesh) probe(ctx context.Context, c tailnet.Machine) (server.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.cfg.BaseURL(c)+"/api/v1/local/info", nil)
	if err != nil {
		return server.Info{}, err
	}
	res, err := m.cfg.Client.Do(req)
	if err != nil {
		return server.Info{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return server.Info{}, fmt.Errorf("status %d", res.StatusCode)
	}
	var info server.Info
	if err := json.NewDecoder(io.LimitReader(res.Body, maxInfoBytes)).Decode(&info); err != nil {
		return server.Info{}, errors.New("the reply is not AgentTree information")
	}
	// The ID check stops another program, or another machine, from being listed under this name.
	if info.ID != c.ID || info.Protocol <= 0 {
		return server.Info{}, errors.New("the reply names a different machine")
	}
	return info, nil
}

// ensureStreams keeps one event stream per online peer while anything is
// listening, and none otherwise. A stream carries load readings only while a
// canvas is open, because producing them costs the peer work every second.
// The caller holds m.mu.
func (m *Mesh) ensureStreams() {
	if m.ctx == nil {
		return
	}
	withMetrics := false
	for _, wants := range m.subs {
		withMetrics = withMetrics || wants
	}
	for id, p := range m.peers {
		wanted := len(m.subs) > 0 && p.machine.State == server.StateOnline
		if !wanted || (p.stop != nil && p.withMetrics != withMetrics) {
			m.stopStream(p)
		}
		if wanted && p.stop == nil {
			ctx, cancel := context.WithCancel(m.ctx)
			p.stop, p.withMetrics = cancel, withMetrics
			go m.stream(ctx, id, m.cfg.BaseURL(p.address), withMetrics)
		}
	}
}

func (m *Mesh) stopStream(p *peer) {
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
}

func (m *Mesh) stream(ctx context.Context, id, base string, withMetrics bool) {
	err := m.readStream(ctx, id, base, withMetrics)
	if ctx.Err() != nil {
		return // stopped on purpose
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return
	}
	p.stop = nil
	if p.machine.State == server.StateOnline {
		// The next poll probes the peer again and reconnects if it answers.
		p.machine.State = server.StateOffline
		m.dirty = true
		m.cfg.Log("mesh: lost the event stream of %s (%s): %v", p.machine.Name, id, err)
		m.emit(event.New("machines", m.machinesLocked()))
	}
}

func (m *Mesh) readStream(ctx context.Context, id, base string, withMetrics bool) error {
	path := "/api/v1/local/events"
	if !withMetrics {
		path += "?metrics=0"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	res, err := m.cfg.Client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return event.Read(res.Body, m.cfg.Idle, func(e event.Event) {
		if ctx.Err() == nil { // a stream being replaced must not write over its successor
			m.handle(id, e)
		}
	})
}

// handle applies one peer event to the cache and relays it.
func (m *Mesh) handle(id string, e event.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return
	}
	e.Machine = id
	switch e.Type {
	case "snapshot":
		var data struct {
			Nodes  []peerNode
			Types  json.RawMessage
			States map[string]json.RawMessage
		}
		if json.Unmarshal(e.Data, &data) != nil {
			return
		}
		p.nodes = make(map[string]peerNode, len(data.Nodes))
		for _, n := range data.Nodes {
			p.nodes[n.ID] = n.Clone()
		}
		p.types, p.states = data.Types, data.States
		if p.states == nil {
			p.states = map[string]json.RawMessage{}
		}
		p.hasSnapshot = true
		e = snapshotEvent(id, p, false)
	case "node":
		var data struct{ Node peerNode }
		if json.Unmarshal(e.Data, &data) != nil || data.Node.ID == "" || !p.hasSnapshot {
			return
		}
		p.nodes[data.Node.ID] = data.Node.Clone()
	case "node.deleted":
		var data struct{ ID string }
		if json.Unmarshal(e.Data, &data) != nil || !p.hasSnapshot {
			return
		}
		delete(p.nodes, data.ID)
		delete(p.states, data.ID)
	case "state":
		var data struct {
			ID    string
			State json.RawMessage
		}
		if json.Unmarshal(e.Data, &data) != nil || data.ID == "" || !p.hasSnapshot || p.states == nil {
			return
		}
		p.states[data.ID] = data.State
		m.emit(e)
		return
	case "types":
		var data struct{ Types json.RawMessage }
		if json.Unmarshal(e.Data, &data) != nil || !p.hasSnapshot {
			return
		}
		p.types = data.Types
	case "metrics":
		m.emitMetrics(e)
		return
	default:
		return
	}
	m.dirty = true
	m.emit(e)
}

func sortedNodes(nodes map[string]peerNode) []peerNode {
	out := make([]peerNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// snapshotEvent is everything known about a peer. A stale snapshot comes from
// the cache of an unreachable peer, so it carries no live states.
func snapshotEvent(id string, p *peer, stale bool) event.Event {
	data := map[string]any{"nodes": sortedNodes(p.nodes), "stale": stale, "states": map[string]json.RawMessage{}}
	if len(p.types) > 0 {
		data["types"] = p.types
	}
	if !stale && p.states != nil {
		data["states"] = p.states
	}
	e := event.New("snapshot", data)
	e.Machine = id
	return e
}

// emit delivers to every subscriber without blocking. The caller holds m.mu.
func (m *Mesh) emit(e event.Event) {
	for ch := range m.subs {
		select {
		case ch <- e:
		default:
			// A canvas that cannot keep up is disconnected; it reconnects and starts from a snapshot.
			delete(m.subs, ch)
			close(ch)
		}
	}
}

// emitMetrics delivers only to the subscribers that asked for load readings. The caller holds m.mu.
func (m *Mesh) emitMetrics(e event.Event) {
	for ch, wants := range m.subs {
		if !wants {
			continue
		}
		select {
		case ch <- e:
		default:
			delete(m.subs, ch)
			close(ch)
		}
	}
}

func (m *Mesh) machinesLocked() []server.Machine {
	list := make([]server.Machine, 0, len(m.peers))
	for _, p := range m.peers {
		list = append(list, p.machine)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}

// Machines lists the known peers, sorted by ID.
func (m *Mesh) Machines() []server.Machine {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.machinesLocked()
}

// CallerMachine maps a verified tailnet connection, never a forwarding header, to a peer.
func (m *Mesh) CallerMachine(remoteAddr string) string {
	ip, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return ""
	}
	status, err := m.cfg.Source.Status(context.Background())
	if err != nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range status.Peers {
		if p.IP == ip && p.UserID == status.Self.UserID && m.peers[p.ID] != nil {
			return p.ID
		}
	}
	return ""
}

// Subscribe returns the peer list, the last known nodes of every peer, then
// live events including load readings. It is meant for a canvas.
func (m *Mesh) Subscribe() (<-chan event.Event, func()) { return m.subscribe(true) }

// SubscribeQuiet is Subscribe without load readings, for consumers that only
// follow nodes and their states.
func (m *Mesh) SubscribeQuiet() (<-chan event.Event, func()) { return m.subscribe(false) }

func (m *Mesh) subscribe(withMetrics bool) (<-chan event.Event, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan event.Event, subscriberBuffer)
	ch <- event.New("machines", m.machinesLocked())
	ids := make([]string, 0, len(m.peers))
	for id, p := range m.peers {
		if p.hasSnapshot {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if len(ch) == cap(ch)-1 {
			break // far more peers than a canvas can show; the rest arrive as live snapshots
		}
		p := m.peers[id]
		ch <- snapshotEvent(id, p, p.machine.State != server.StateOnline)
	}
	m.subs[ch] = withMetrics
	m.ensureStreams()
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := m.subs[ch]; ok {
			delete(m.subs, ch)
			close(ch)
		}
		m.ensureStreams()
	}
}

// Forward returns a handler that sends a request to the peer, if it is online.
func (m *Mesh) Forward(machine string) (http.Handler, bool) {
	m.mu.Lock()
	p := m.peers[machine]
	if p == nil || p.machine.State != server.StateOnline {
		m.mu.Unlock()
		return nil, false
	}
	base := m.cfg.BaseURL(p.address)
	m.mu.Unlock()
	target, err := url.Parse(base)
	if err != nil {
		return nil, false
	}
	proxy := &httputil.ReverseProxy{
		Transport:     m.forwardTransport,
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			m.cfg.Log("mesh: forward to %s: %v", machine, err)
			auth.Error(w, http.StatusBadGateway, "offline", "That computer is offline.")
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// JSON MCP tool replies may take ten minutes; git installation may take two.
		headerWait := time.Duration(0)
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/local/plugins" {
			headerWait = 2*time.Minute + headerTimeout
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/local/tunnel/") && r.Header.Get("Mcp-Protocol-Version") != "" {
			headerWait = 10*time.Minute + 10*time.Second
		}
		if headerWait > 0 {
			if transport, ok := proxy.Transport.(*http.Transport); ok {
				transport = transport.Clone()
				transport.ResponseHeaderTimeout = headerWait
				defer transport.CloseIdleConnections()
				installProxy := *proxy
				installProxy.Transport = transport
				installProxy.ServeHTTP(w, r)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}), true
}
