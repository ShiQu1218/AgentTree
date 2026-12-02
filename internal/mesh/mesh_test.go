package mesh_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/mesh"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/store"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

const (
	poll = 20 * time.Millisecond
	idle = 200 * time.Millisecond
)

var selfMachine = tailnet.Machine{ID: "nSELF", Name: "alpha", IP: "100.64.0.1", UserID: 7, Online: true}

func machine(id string, user int64) tailnet.Machine {
	return tailnet.Machine{ID: id, Name: "host-" + id, DNSName: id + ".example.ts.net", OS: "linux", IP: "100.64.0." + id[1:], UserID: user, Online: true}
}

// world maps machine IDs to test servers and records what each one was asked.
type world struct {
	t      *testing.T
	mu     sync.Mutex
	urls   map[string]string
	events map[string]*atomic.Int64
	logs   []string
}

func newWorld(t *testing.T) *world {
	return &world{t: t, urls: map[string]string{}, events: map[string]*atomic.Int64{}}
}

func (w *world) serve(id string, h http.Handler) *httptest.Server {
	w.mu.Lock()
	counter, ok := w.events[id]
	if !ok {
		counter = &atomic.Int64{}
		w.events[id] = counter
	}
	w.mu.Unlock()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/local/events" {
			counter.Add(1)
		}
		h.ServeHTTP(rw, r)
	}))
	w.t.Cleanup(srv.Close)
	w.mu.Lock()
	w.urls[id] = srv.URL
	w.mu.Unlock()
	return srv
}

// peer starts a real AgentTree server for the machine id.
func (w *world) peer(id string, protocol int) (*httptest.Server, *store.Store) {
	st, err := store.Open(w.t.TempDir(), id, "host-"+id, graph.Builtins())
	if err != nil {
		w.t.Fatal(err)
	}
	h := server.New(server.Options{Store: st, Ping: 20 * time.Millisecond, Info: func() server.Info {
		return server.Info{ID: id, Name: "host-" + id, Version: "test", Protocol: protocol}
	}})
	return w.serve(id, h), st
}

func (w *world) baseURL(m tailnet.Machine) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if u, ok := w.urls[m.ID]; ok {
		return u
	}
	return "http://127.0.0.1:1" // nothing listens here
}

func (w *world) logf(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.logs = append(w.logs, format)
	_ = args
}

func (w *world) logCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.logs)
}

func (w *world) eventRequests(id string) int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if c, ok := w.events[id]; ok {
		return c.Load()
	}
	return 0
}

func (w *world) start(fake *tailnettest.Fake, cacheDir string) *mesh.Mesh {
	if cacheDir == "" {
		cacheDir = w.t.TempDir()
	}
	m := mesh.New(mesh.Config{Source: fake, Port: 7717, Protocol: server.Protocol, CacheDir: cacheDir, Poll: poll, Idle: idle, BaseURL: w.baseURL, Log: w.logf})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	w.t.Cleanup(func() { cancel(); <-done })
	return m
}

func fakeWith(peers ...tailnet.Machine) *tailnettest.Fake {
	f := &tailnettest.Fake{}
	f.Set(tailnet.Status{Self: selfMachine, Peers: peers}, nil)
	return f
}

func TestCallerMachineUsesPeerAddress(t *testing.T) {
	w := newWorld(t)
	w.peer("n2", server.Protocol)
	fake := fakeWith(machine("n2", 7))
	m := w.start(fake, "")
	eventually(t, "peer online", func() bool { return state(m, "n2") == "online" })
	for _, tc := range []struct{ addr, want string }{
		{"100.64.0.2:1234", "n2"},
		{"100.64.0.3:1234", ""},
		{"127.0.0.1:1234", ""},
		{"100.64.0.2", ""},
	} {
		if got := m.CallerMachine(tc.addr); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.addr, got, tc.want)
		}
	}
	// A same-user device inheriting a known peer's IP must not inherit its grants.
	replacement := machine("n3", 7)
	replacement.IP = "100.64.0.2"
	fake.Set(tailnet.Status{Self: selfMachine, Peers: []tailnet.Machine{replacement}}, nil)
	if got := m.CallerMachine("100.64.0.2:1234"); got != "" {
		t.Fatalf("stale address mapped to %q", got)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func state(m *mesh.Mesh, id string) string {
	for _, p := range m.Machines() {
		if p.ID == id {
			return p.State
		}
	}
	return ""
}

func next(t *testing.T, ch <-chan event.Event, typ, machineID string) event.Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("subscription closed while waiting for %q", typ)
			}
			if e.Type == typ && (machineID == "" || e.Machine == machineID) {
				return e
			}
		case <-deadline:
			t.Fatalf("no %q event for %q", typ, machineID)
		}
	}
}

type snapshot struct {
	Nodes []graph.Node
	Stale bool
}

func decodeSnapshot(t *testing.T, e event.Event) snapshot {
	t.Helper()
	var s snapshot
	if err := json.Unmarshal(e.Data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func loadNode(id string) graph.Node {
	return graph.Node{Type: "load", Title: "Load", Inputs: map[string][]graph.Ref{"host": {{Machine: id, Node: "computer", Port: "host"}}}}
}

func TestDiscoversSameUserPeers(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	w.peer("nX", server.Protocol)
	m := w.start(fakeWith(machine("nB", 7), machine("nX", 9)), "")
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
	got := m.Machines()
	if len(got) != 1 || got[0].ID != "nB" || got[0].Name != "host-nB" || got[0].Self {
		t.Fatalf("machines = %+v", got)
	}
}

func TestIgnoresOfflineTailscalePeer(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	b := machine("nB", 7)
	b.Online = false
	m := w.start(fakeWith(b), "")
	time.Sleep(5 * poll)
	if len(m.Machines()) != 0 {
		t.Fatalf("machines = %+v", m.Machines())
	}
}

func TestIgnoresNonAgentTree(t *testing.T) {
	w := newWorld(t)
	w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(rw, "<html>") }))
	m := w.start(fakeWith(machine("nB", 7)), "")
	time.Sleep(10 * poll)
	if len(m.Machines()) != 0 {
		t.Fatalf("machines = %+v", m.Machines())
	}
	if w.logCount() != 1 {
		t.Fatalf("log lines = %d, want 1", w.logCount())
	}
}

func TestIgnoresImpostor(t *testing.T) {
	// A server that answers as a different machine must not be listed under this one.
	w := newWorld(t)
	st, _ := store.Open(t.TempDir(), "nOTHER", "x", graph.Builtins())
	w.serve("nB", server.New(server.Options{Store: st, Info: func() server.Info {
		return server.Info{ID: "nOTHER", Protocol: server.Protocol}
	}}))
	m := w.start(fakeWith(machine("nB", 7)), "")
	time.Sleep(5 * poll)
	if len(m.Machines()) != 0 {
		t.Fatalf("machines = %+v", m.Machines())
	}
}

func TestIncompatible(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol+1)
	m := w.start(fakeWith(machine("nB", 7)), "")
	ch, cancel := m.Subscribe()
	defer cancel()
	eventually(t, "nB incompatible", func() bool { return state(m, "nB") == "incompatible" })
	time.Sleep(5 * poll)
	if n := w.eventRequests("nB"); n != 0 {
		t.Fatalf("event requests = %d", n)
	}
	if _, ok := m.Forward("nB"); ok {
		t.Fatal("an incompatible peer must not be forwarded to")
	}
	_ = ch
}

func TestStreamRelay(t *testing.T) {
	w := newWorld(t)
	_, st := w.peer("nB", server.Protocol)
	m := w.start(fakeWith(machine("nB", 7)), "")
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "machines", "")
	if s := decodeSnapshot(t, next(t, ch, "snapshot", "nB")); len(s.Nodes) != 1 || s.Stale {
		t.Fatalf("snapshot = %+v", s)
	}
	created, err := st.Create(loadNode("nB"))
	if err != nil {
		t.Fatal(err)
	}
	var up struct{ Node graph.Node }
	_ = json.Unmarshal(next(t, ch, "node", "nB").Data, &up)
	if up.Node.ID != created.ID {
		t.Fatalf("node event = %+v", up)
	}
}

func TestNoStreamWithoutSubscriber(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	m := w.start(fakeWith(machine("nB", 7)), "")
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
	time.Sleep(5 * poll)
	if n := w.eventRequests("nB"); n != 0 {
		t.Fatalf("event requests = %d", n)
	}
	ch, cancel := m.Subscribe()
	next(t, ch, "snapshot", "nB")
	cancel()
	before := w.eventRequests("nB")
	time.Sleep(5 * poll)
	if after := w.eventRequests("nB"); after != before {
		t.Fatalf("streams kept reconnecting after the last subscriber left: %d -> %d", before, after)
	}
}

func TestSilentStreamReconnectsWithoutGoingOffline(t *testing.T) {
	w := newWorld(t)
	st, _ := store.Open(t.TempDir(), "nB", "host-nB", graph.Builtins())
	real := server.New(server.Options{Store: st, Info: func() server.Info { return server.Info{ID: "nB", Protocol: server.Protocol} }})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/local/events" {
			real.ServeHTTP(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		_ = event.Write(rw, event.New("snapshot", map[string]any{"nodes": st.List()}))
		rw.(http.Flusher).Flush()
		select { // then say nothing, not even a ping
		case <-release:
		case <-r.Context().Done():
		}
	}))
	m := w.start(fakeWith(machine("nB", 7)), "")
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "snapshot", "nB")
	// The peer still answers probes, so each silent stream is replaced by a new one, which
	// opens with a fresh snapshot, and the peer never shows offline. Run past offlineAfter
	// (3) silent streams: before the fix the third took the peer offline for a poll.
	deadline := time.After(10 * time.Second)
	for reconnects := 0; reconnects < 5; {
		select {
		case e := <-ch:
			switch {
			case e.Type == "snapshot" && e.Machine == "nB":
				reconnects++
			case e.Type == "machines":
				var list []server.Machine
				_ = json.Unmarshal(e.Data, &list)
				for _, mc := range list {
					if mc.State != "online" {
						t.Fatalf("after %d reconnect(s) %s shows %s", reconnects, mc.ID, mc.State)
					}
				}
			}
		case <-deadline:
			t.Fatalf("silent stream not replaced in time")
		}
	}
}

func TestReconnects(t *testing.T) {
	w := newWorld(t)
	srv, _ := w.peer("nB", server.Protocol)
	m := w.start(fakeWith(machine("nB", 7)), "")
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "snapshot", "nB")
	srv.CloseClientConnections()
	srv.Close()
	eventually(t, "nB offline", func() bool { return state(m, "nB") == "offline" })
	w.peer("nB", server.Protocol)
	eventually(t, "nB online again", func() bool { return state(m, "nB") == "online" })
	for {
		if s := decodeSnapshot(t, next(t, ch, "snapshot", "nB")); !s.Stale {
			break
		}
	}
}

func TestCacheSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t)
	srv, st := w.peer("nB", server.Protocol)
	if _, err := st.Create(loadNode("nB")); err != nil {
		t.Fatal(err)
	}
	fake := fakeWith(machine("nB", 7))
	m := mesh.New(mesh.Config{Source: fake, Port: 7717, Protocol: server.Protocol, CacheDir: dir, Poll: poll, Idle: idle, BaseURL: w.baseURL, Log: w.logf})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	ch, cancel := m.Subscribe()
	if s := decodeSnapshot(t, next(t, ch, "snapshot", "nB")); len(s.Nodes) != 2 {
		t.Fatalf("snapshot = %+v", s)
	}
	cancel()
	stop()
	<-done // Run saves the cache before it returns
	srv.CloseClientConnections()
	srv.Close()

	second := w.start(fake, dir)
	if state(second, "nB") != "offline" {
		t.Fatalf("machines = %+v", second.Machines())
	}
	ch2, cancel2 := second.Subscribe()
	defer cancel2()
	if s := decodeSnapshot(t, next(t, ch2, "snapshot", "nB")); !s.Stale || len(s.Nodes) != 2 {
		t.Fatalf("snapshot = %+v", s)
	}
	time.Sleep(5 * poll)
	if state(second, "nB") != "offline" {
		t.Fatalf("an unreachable cached peer must stay listed as offline: %+v", second.Machines())
	}
}

func TestCorruptCacheIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := writeFile(dir, "peers.json", "{not json"); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	m := w.start(fakeWith(machine("nB", 7)), dir)
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
}

func TestTailscaleDown(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	fake := fakeWith(machine("nB", 7))
	m := w.start(fake, "")
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "snapshot", "nB")
	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	eventually(t, "nB offline", func() bool { return state(m, "nB") == "offline" })
	if _, ok := m.Forward("nB"); ok {
		t.Fatal("an offline peer must not be forwarded to")
	}
}

func TestForward(t *testing.T) {
	w := newWorld(t)
	_, st := w.peer("nB", server.Protocol)
	m := w.start(fakeWith(machine("nB", 7)), "")
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
	h, ok := m.Forward("nB")
	if !ok {
		t.Fatal("no forwarder for nB")
	}
	body := `{"type":"load","title":"Load","inputs":{"host":[{"machine":"nB","node":"computer","port":"host"}]}}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/local/nodes", strings.NewReader(body)))
	if rec.Code != 201 || len(st.List()) != 2 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, ok := m.Forward("nZ"); ok {
		t.Fatal("unexpected forwarder for an unknown machine")
	}
}

func TestForgetsDeviceRemovedFromTailnet(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	fake := fakeWith(machine("nB", 7))
	m := w.start(fake, "")
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "snapshot", "nB")
	// Tailscale no longer lists the device at all, unlike a device that is only switched off.
	fake.Set(tailnet.Status{Self: selfMachine}, nil)
	eventually(t, "nB forgotten", func() bool { return len(m.Machines()) == 0 })
}

func TestKeepsSwitchedOffDevice(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	fake := fakeWith(machine("nB", 7))
	m := w.start(fake, "")
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "snapshot", "nB")
	off := machine("nB", 7)
	off.Online = false
	fake.Set(tailnet.Status{Self: selfMachine, Peers: []tailnet.Machine{off}}, nil)
	eventually(t, "nB offline", func() bool { return state(m, "nB") == "offline" })
	time.Sleep(5 * poll)
	if state(m, "nB") != "offline" {
		t.Fatalf("a switched-off device must stay listed: %+v", m.Machines())
	}
}

func lastSeen(t *testing.T, m *mesh.Mesh, id string) time.Time {
	t.Helper()
	for _, p := range m.Machines() {
		if p.ID == id {
			if p.LastSeen == "" {
				return time.Time{}
			}
			at, err := time.Parse(time.RFC3339, p.LastSeen)
			if err != nil {
				t.Fatalf("lastSeen %q: %v", p.LastSeen, err)
			}
			return at
		}
	}
	t.Fatalf("%s not listed", id)
	return time.Time{}
}

// An offline computer says when it was last online, also after this daemon restarts.
func TestOfflinePeerKeepsLastSeen(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	fake := fakeWith(machine("nB", 7))
	m := mesh.New(mesh.Config{Source: fake, Port: 7717, Protocol: server.Protocol, CacheDir: dir, Poll: poll, Idle: idle, BaseURL: w.baseURL, Log: w.logf})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	ch, cancel := m.Subscribe()
	next(t, ch, "snapshot", "nB")
	if !lastSeen(t, m, "nB").IsZero() {
		t.Fatal("an online peer has no last-seen time")
	}
	before := time.Now().Add(-time.Second)
	off := machine("nB", 7)
	off.Online = false
	fake.Set(tailnet.Status{Self: selfMachine, Peers: []tailnet.Machine{off}}, nil)
	eventually(t, "nB offline", func() bool { return state(m, "nB") == "offline" })
	seen := lastSeen(t, m, "nB")
	if seen.Before(before) || seen.After(time.Now().Add(time.Second)) {
		t.Fatalf("lastSeen = %v, want about now", seen)
	}
	cancel()
	stop()
	<-done

	second := w.start(fake, dir)
	if got := lastSeen(t, second, "nB"); !got.Equal(seen) {
		t.Fatalf("after restart lastSeen = %v, want %v", got, seen)
	}
}

func TestShutdownSavesOnlinePeerWithShutdownTime(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	fake := fakeWith(machine("nB", 7))
	m := mesh.New(mesh.Config{Source: fake, Port: 7717, Protocol: server.Protocol, CacheDir: dir, Poll: poll, Idle: idle, BaseURL: w.baseURL, Log: w.logf})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	ch, cancel := m.Subscribe()
	next(t, ch, "snapshot", "nB")
	eventually(t, "cache saved", func() bool {
		_, err := os.Stat(filepath.Join(dir, "peers.json"))
		return err == nil
	})
	// Nothing changes for a while, so the periodic save does not run again.
	time.Sleep(2 * time.Second)
	before := time.Now().Truncate(time.Second)
	cancel()
	stop()
	<-done

	off := machine("nB", 7)
	off.Online = false
	fake.Set(tailnet.Status{Self: selfMachine, Peers: []tailnet.Machine{off}}, nil)
	second := w.start(fake, dir)
	if got := lastSeen(t, second, "nB"); got.Before(before) {
		t.Fatalf("after restart lastSeen = %v, want the shutdown time (>= %v)", got, before)
	}
}

// A peer busy generating may miss a probe; only offlineAfter misses in a row take it
// offline, so the streams it carries are not cut by one slow answer.
func TestPeerStaysOnlineThroughMissedProbes(t *testing.T) {
	w := newWorld(t)
	st, _ := store.Open(t.TempDir(), "nB", "host-nB", graph.Builtins())
	real := server.New(server.Options{Store: st, Ping: 20 * time.Millisecond, Info: func() server.Info {
		return server.Info{ID: "nB", Name: "host-nB", Version: "test", Protocol: server.Protocol}
	}})
	var failInfo atomic.Int64 // probes still to fail
	w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/local/info" && failInfo.Add(-1) >= 0 {
			http.Error(rw, "busy", http.StatusServiceUnavailable)
			return
		}
		real.ServeHTTP(rw, r)
	}))
	m := w.start(fakeWith(machine("nB", 7)), "")
	ch, cancel := m.Subscribe()
	defer cancel()
	next(t, ch, "snapshot", "nB")
	streams := w.eventRequests("nB")

	failInfo.Store(2) // two misses in a row: still online, stream untouched
	for deadline := time.Now().Add(2 * time.Second); failInfo.Load() > -3; {
		if state(m, "nB") != "online" {
			t.Fatal("peer went offline after fewer than 3 missed probes")
		}
		if time.Now().After(deadline) {
			t.Fatal("probes did not run")
		}
		time.Sleep(poll / 4)
	}
	if got := w.eventRequests("nB"); got != streams {
		t.Fatalf("event stream reopened %d times during missed probes", got-streams)
	}

	failInfo.Store(1 << 30) // a peer that stays silent still goes offline
	eventually(t, "nB offline", func() bool { return state(m, "nB") == "offline" })
}
