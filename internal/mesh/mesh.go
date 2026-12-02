// Package mesh finds the other AgentTree daemons of the same Tailscale user and
// the peers listed for Cloudflare, relays their events and forwards writes to them.
package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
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
	remoteTimeout    = 5 * time.Second // a probe through Cloudflare crosses the internet twice
	headerTimeout    = 5 * time.Second
	tunnelHeaderWait = 10*time.Minute + 10*time.Second
	saveInterval     = time.Second
	// offlineAfter failed probes in a row take an online peer offline. One slow answer from a
	// peer busy generating must not end every stream it carries.
	offlineAfter     = 3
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
	// Remotes are peers at fixed addresses, used when Tailscale does not reach them.
	Remotes      []Remote
	RemoteClient *http.Client // required with Remotes: it proves who this machine is
}

var osPattern = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// Remote is a peer reached through Cloudflare instead of a Tailscale address.
type Remote struct {
	ID, Name string
	URL      string // https://<hostname>
}

// candidate is one way to reach a device that may be a peer.
type candidate struct {
	id, name, dnsName, os string
	base                  string
	remote                bool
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
	base        string // where to reach it; set while it is a candidate
	remote      bool   // reached through Cloudflare
	nodes       map[string]peerNode
	types       json.RawMessage            // the peer's node types, passed on as received
	states      map[string]json.RawMessage // live node states; never cached on disk
	hasSnapshot bool
	stop        context.CancelFunc // non-nil while a stream is running
	withMetrics bool               // whether the running stream asked for load readings
	lostStreams int                // event streams lost in a row while online
}

type Mesh struct {
	cfg Config

	mu      sync.Mutex
	ctx     context.Context // set by Run
	peers   map[string]*peer
	subs    map[chan event.Event]bool // true: the subscriber wants load readings
	notPeer map[string]bool           // devices already reported as not running AgentTree
	missed  map[string]int            // failed probes in a row of a peer that is still online
	// authOnly subscribers receive peer lists only from successful discovery polls,
	// because they revoke grants for any machine a list leaves out.
	authOnly   map[chan event.Event]bool
	discovered bool // a discovery poll has succeeded since start
	authStale  bool // authOnly subscribers missed a peer list change
	// known holds every device the last successful poll found on the tailnet or in
	// Remotes, reachable or not, so a switched-off peer keeps its grants.
	known            map[string]bool
	dirty            bool
	lastSaved        time.Time
	forwardTransport http.RoundTripper
	// tunnelTransport serves local tunnel routes: LLM prefill and MCP tool calls may take
	// ten minutes before the first header. Built once so keep-alive connections are reused.
	tunnelTransport http.RoundTripper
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
	m := &Mesh{cfg: c, peers: map[string]*peer{}, subs: map[chan event.Event]bool{}, notPeer: map[string]bool{}, missed: map[string]int{}, authOnly: map[chan event.Event]bool{}}
	m.forwardTransport = c.Client.Transport
	if t, ok := c.Client.Transport.(*http.Transport); ok {
		forward := t.Clone()
		if defaultClient {
			forward.DialContext = (&net.Dialer{Timeout: 30 * time.Second}).DialContext
		}
		forward.ResponseHeaderTimeout = 30 * time.Second
		m.forwardTransport = forward
	}
	m.tunnelTransport = m.forwardTransport
	if t, ok := m.forwardTransport.(*http.Transport); ok {
		tunnel := t.Clone()
		tunnel.ResponseHeaderTimeout = tunnelHeaderWait
		m.tunnelTransport = tunnel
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
			online := false
			for _, p := range m.peers {
				m.stopStream(p)
				online = online || p.machine.State != server.StateOffline
			}
			// An online peer is saved with the shutdown time as its last-seen time,
			// even when nothing else changed since the last save.
			if m.dirty || online {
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
	var direct []candidate
	known := map[string]bool{} // every device that may be a peer, switched on or not
	if err == nil {
		for _, p := range st.Peers {
			if p.UserID != st.Self.UserID || p.ID == st.Self.ID {
				continue
			}
			known[p.ID] = true
			if p.Online && p.IP != "" {
				direct = append(direct, candidate{id: p.ID, name: p.Name, dnsName: p.DNSName, os: p.OS, base: m.cfg.BaseURL(p)})
			}
		}
	}
	found := m.probeAll(ctx, direct)
	// Cloudflare only carries what Tailscale does not reach.
	var remote []candidate
	for _, r := range m.cfg.Remotes {
		known[r.ID] = true
		if res, tried := found[r.ID]; !tried || res.err != nil {
			remote = append(remote, candidate{id: r.ID, name: r.Name, dnsName: strings.TrimPrefix(r.URL, "https://"), base: r.URL, remote: true})
		}
	}
	for id, res := range m.probeAll(ctx, remote) {
		if _, tried := found[id]; !tried || res.err == nil {
			found[id] = res
		}
	}
	if ctx.Err() != nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for id, res := range found {
		c := res.candidate
		if res.err != nil {
			if p := m.peers[id]; p != nil && p.machine.State == server.StateOnline && m.missed[id] < offlineAfter-1 {
				m.missed[id]++
				m.cfg.Log("mesh: %s (%s) missed a probe (%d of %d): %v", c.name, id, m.missed[id], offlineAfter, res.err)
				continue // still listed and not notPeer, so it stays online with its stream
			}
			delete(m.missed, id)
			if !m.notPeer[id] {
				m.notPeer[id] = true
				m.cfg.Log("mesh: %s (%s) is not answering as an AgentTree peer: %v", c.name, id, res.err)
			}
			continue
		}
		delete(m.notPeer, id)
		delete(m.missed, id)
		p := m.peers[id]
		if p == nil {
			p = &peer{}
			m.peers[id] = p
		}
		state := server.StateOnline
		if res.info.Protocol != m.cfg.Protocol {
			state = server.StateIncompatible
		}
		next := server.Machine{ID: id, Name: c.name, DNSName: c.dnsName, OS: c.os, State: state, Version: res.info.Version, Protocol: res.info.Protocol}
		if c.remote && osPattern.MatchString(res.info.OS) {
			next.OS = res.info.OS // Tailscale is not there to say; the canvas shows this string
		}
		if p.machine != next {
			p.machine, changed = next, true
		}
		if p.base != c.base || p.remote != c.remote {
			m.stopStream(p) // its stream follows the old route
			p.base, p.remote = c.base, c.remote
		}
	}
	for id := range m.notPeer {
		if _, listed := found[id]; !listed {
			delete(m.notPeer, id)
		}
	}
	for id := range m.missed {
		if _, listed := found[id]; !listed {
			delete(m.missed, id)
		}
	}
	for id, p := range m.peers {
		if _, listed := found[id]; listed && !m.notPeer[id] {
			continue
		}
		m.stopStream(p)
		switch {
		case !p.hasSnapshot, err == nil && !known[id]:
			// Nothing worth showing, or the device was removed from the tailnet
			// and the peer list, and would otherwise stay on the canvas forever.
			delete(m.peers, id)
			changed = true
		case p.machine.State != server.StateOffline:
			markOffline(p)
			changed = true
		}
	}
	// A failed Tailscale status says nothing about which peers still exist.
	authoritative := err == nil
	if authoritative && !m.discovered {
		m.discovered, m.authStale = true, true // authOnly subscribers have no list yet
	}
	if changed && !authoritative {
		m.authStale = true
	}
	if authoritative && !maps.Equal(m.known, known) {
		m.known, m.authStale = known, true
	}
	toAuth := authoritative && (changed || m.authStale)
	if changed || toAuth {
		m.dirty = m.dirty || changed
		if toAuth {
			m.authStale = false
		}
		m.emitMachines(changed, toAuth)
	}
	m.ensureStreams()
}

type probeResult struct {
	candidate candidate
	info      server.Info
	err       error
}

func (m *Mesh) probeAll(ctx context.Context, candidates []candidate) map[string]probeResult {
	results := make(map[string]probeResult, len(candidates))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range candidates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := m.probe(ctx, c)
			mu.Lock()
			results[c.id] = probeResult{candidate: c, info: info, err: err}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results
}

// client returns the HTTP client for one kind of route.
func (m *Mesh) client(remote bool) *http.Client {
	if remote {
		return m.cfg.RemoteClient
	}
	return m.cfg.Client
}

func (m *Mesh) probe(ctx context.Context, c candidate) (server.Info, error) {
	timeout := probeTimeout
	if c.remote {
		timeout = remoteTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/local/info", nil)
	if err != nil {
		return server.Info{}, err
	}
	res, err := m.client(c.remote).Do(req)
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
	if info.ID != c.id || info.Protocol <= 0 {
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
			go m.stream(ctx, id, p.base, p.remote, withMetrics)
		}
	}
}

func (m *Mesh) stopStream(p *peer) {
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
}

func (m *Mesh) stream(ctx context.Context, id, base string, remote, withMetrics bool) {
	started := time.Now()
	err := m.readStream(ctx, id, base, remote, withMetrics)
	if ctx.Err() != nil {
		return // stopped on purpose
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Streams are stopped under the lock: checked again here, a stream that was
	// replaced while it waited cannot write over its successor.
	if ctx.Err() != nil {
		return
	}
	p := m.peers[id]
	if p == nil {
		return
	}
	p.stop = nil
	if p.machine.State == server.StateOnline {
		// The next poll probes the peer again and reconnects if it answers. Like probes, a
		// peer keeps its wires until offlineAfter streams in a row are lost; a stream that
		// outlived two idle windows was healthy and starts the count again. A successful
		// probe does not, or a peer whose streams always go silent would never go offline.
		if time.Since(started) > 2*m.cfg.Idle {
			p.lostStreams = 0
		}
		if p.lostStreams++; p.lostStreams < offlineAfter {
			m.cfg.Log("mesh: lost the event stream of %s (%s) (%d of %d): %v", p.machine.Name, id, p.lostStreams, offlineAfter, err)
			return
		}
		p.lostStreams = 0
		markOffline(p)
		m.dirty = true
		m.cfg.Log("mesh: lost the event stream of %s (%s): %v", p.machine.Name, id, err)
		m.emitMachines(true, false) // not a discovery result: grant consumers must not see it
	}
}

func (m *Mesh) readStream(ctx context.Context, id, base string, remote, withMetrics bool) error {
	path := "/api/v1/local/events"
	if !withMetrics {
		path += "?metrics=0"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	res, err := m.client(remote).Do(req)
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
			delete(m.authOnly, ch)
			close(ch)
		}
	}
}

// emitMachines delivers a peer list to the subscribers that take it. The caller holds m.mu.
func (m *Mesh) emitMachines(toAll, toAuth bool) {
	all, auth := event.New("machines", m.machinesLocked()), event.New("machines", m.authMachinesLocked())
	for ch := range m.subs {
		if m.authOnly[ch] && !toAuth || !m.authOnly[ch] && !toAll {
			continue
		}
		e := all
		if m.authOnly[ch] {
			e = auth
		}
		select {
		case ch <- e:
		default:
			delete(m.subs, ch)
			delete(m.authOnly, ch)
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
			delete(m.authOnly, ch)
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

// authMachinesLocked adds the known devices that are not peers yet, such as one
// switched off since before the cache existed, so their grants survive.
func (m *Mesh) authMachinesLocked() []server.Machine {
	list := m.machinesLocked()
	for id := range m.known {
		if m.peers[id] == nil {
			list = append(list, server.Machine{ID: id, State: server.StateOffline})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}

// markOffline records that a peer stopped answering, and when.
func markOffline(p *peer) {
	p.machine.State = server.StateOffline
	p.machine.LastSeen = time.Now().UTC().Format(time.RFC3339)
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
func (m *Mesh) Subscribe() (<-chan event.Event, func()) { return m.subscribe(true, false) }

// SubscribeQuiet is Subscribe without load readings, for consumers that only
// follow nodes and their states.
func (m *Mesh) SubscribeQuiet() (<-chan event.Event, func()) { return m.subscribe(false, false) }

// SubscribeAuthoritative is SubscribeQuiet for consumers that revoke grants of machines
// missing from a peer list: it receives peer lists only from successful discovery polls,
// never the disk cache or a poll that could not reach Tailscale.
func (m *Mesh) SubscribeAuthoritative() (<-chan event.Event, func()) {
	return m.subscribe(false, true)
}

func (m *Mesh) subscribe(withMetrics, authOnly bool) (<-chan event.Event, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan event.Event, subscriberBuffer)
	if !authOnly {
		ch <- event.New("machines", m.machinesLocked())
	} else if m.discovered {
		ch <- event.New("machines", m.authMachinesLocked())
	}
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
	if authOnly {
		m.authOnly[ch] = true
	}
	m.ensureStreams()
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := m.subs[ch]; ok {
			delete(m.subs, ch)
			delete(m.authOnly, ch)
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
	base, transport, tunnelTransport, remote := p.base, m.forwardTransport, m.tunnelTransport, p.remote
	if remote {
		// Cloudflare ends a request that has not answered within 100 seconds,
		// whatever this side would wait.
		transport = m.cfg.RemoteClient.Transport
	}
	m.mu.Unlock()
	target, err := url.Parse(base)
	if err != nil {
		return nil, false
	}
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			if remote {
				// Access may answer with a cookie holding this machine's token for the peer.
				res.Header.Del("Set-Cookie")
			}
			return nil
		},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			m.cfg.Log("mesh: forward to %s: %v", machine, err)
			auth.Error(w, http.StatusBadGateway, "offline", "That computer is offline.")
		},
	}
	tunnelProxy := *proxy
	tunnelProxy.Transport = tunnelTransport
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !remote && strings.HasPrefix(r.URL.Path, "/api/v1/local/tunnel/") {
			tunnelProxy.ServeHTTP(w, r)
			return
		}
		// Git installation may take two minutes.
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/local/plugins" {
			if transport, ok := proxy.Transport.(*http.Transport); ok {
				transport = transport.Clone()
				transport.ResponseHeaderTimeout = 2*time.Minute + headerTimeout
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
