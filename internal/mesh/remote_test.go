package mesh_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/mesh"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

// counted is the remote client's transport: it counts what goes through Cloudflare.
type counted struct{ n atomic.Int64 }

func (c *counted) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}

func (w *world) startWithRemotes(fake *tailnettest.Fake, cacheDir string, remotes []mesh.Remote) (*mesh.Mesh, *counted) {
	if cacheDir == "" {
		cacheDir = w.t.TempDir()
	}
	transport := &counted{}
	m := mesh.New(mesh.Config{Source: fake, Port: 7717, Protocol: server.Protocol, CacheDir: cacheDir, Poll: poll, Idle: idle, BaseURL: w.baseURL, Log: w.logf,
		Remotes: remotes, RemoteClient: &http.Client{Transport: transport}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	w.t.Cleanup(func() { cancel(); <-done })
	return m, transport
}

func TestRemotePeerIsReachedWithoutTailscale(t *testing.T) {
	w := newWorld(t)
	srv, _ := w.peer("n5", server.Protocol)
	down := &tailnettest.Fake{}
	down.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	m, transport := w.startWithRemotes(down, "", []mesh.Remote{{ID: "n5", Name: "far", URL: srv.URL}})
	eventually(t, "remote peer online", func() bool { return state(m, "n5") == "online" })
	if list := m.Machines(); len(list) != 1 || list[0].Name != "far" || list[0].Version != "test" {
		t.Fatalf("machines: %+v", list)
	}
	ch, stop := m.Subscribe()
	defer stop()
	if got := decodeSnapshot(t, next(t, ch, "snapshot", "n5")); len(got.Nodes) != 1 {
		t.Fatalf("snapshot: %+v", got)
	}
	before := transport.n.Load()
	forward, ok := m.Forward("n5")
	if !ok {
		t.Fatal("no forward to an online remote peer")
	}
	rec := httptest.NewRecorder()
	forward.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/local/info", nil))
	if rec.Code != 200 || transport.n.Load() == before {
		t.Fatalf("forward: status %d, through the remote client: %v", rec.Code, transport.n.Load() > before)
	}
	// The address of a caller never identifies a remote peer.
	if got := m.CallerMachine(srv.Listener.Addr().String()); got != "" {
		t.Fatalf("address mapped to %q", got)
	}
}

func TestTailscaleIsPreferredAndCloudflareTakesOver(t *testing.T) {
	w := newWorld(t)
	srv, _ := w.peer("n2", server.Protocol)
	fake := fakeWith(machine("n2", 7))
	m, transport := w.startWithRemotes(fake, "", []mesh.Remote{{ID: "n2", Name: "far", URL: srv.URL}})
	ch, stop := m.Subscribe()
	defer stop()
	next(t, ch, "snapshot", "n2")
	if transport.n.Load() != 0 {
		t.Fatal("Cloudflare was used although Tailscale reaches the peer")
	}
	offline := machine("n2", 7)
	offline.Online = false
	fake.Set(tailnet.Status{Self: selfMachine, Peers: []tailnet.Machine{offline}}, nil)
	eventually(t, "the route moves to Cloudflare", func() bool { return transport.n.Load() > 0 })
	next(t, ch, "snapshot", "n2") // the stream restarted on the new route
	if state(m, "n2") != "online" {
		t.Fatalf("state %q after the route moved", state(m, "n2"))
	}
}

func TestRemoteThatNamesAnotherMachineIsRefused(t *testing.T) {
	w := newWorld(t)
	srv, _ := w.peer("n6", server.Protocol)
	m, _ := w.startWithRemotes(fakeWith(), "", []mesh.Remote{{ID: "n5", Name: "far", URL: srv.URL}})
	eventually(t, "the mismatch is logged", func() bool { return w.logCount() > 0 })
	if len(m.Machines()) != 0 {
		t.Fatalf("listed: %+v", m.Machines())
	}
}

func TestUnlistedRemoteLeavesTheCanvas(t *testing.T) {
	w := newWorld(t)
	srv, _ := w.peer("n5", server.Protocol)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	first := mesh.New(mesh.Config{Source: fakeWith(), Protocol: server.Protocol, CacheDir: dir, Poll: poll, Idle: idle, BaseURL: w.baseURL, Log: w.logf,
		Remotes: []mesh.Remote{{ID: "n5", Name: "far", URL: srv.URL}}, RemoteClient: http.DefaultClient})
	done := make(chan struct{})
	go func() { first.Run(ctx); close(done) }()
	ch, stop := first.Subscribe()
	next(t, ch, "snapshot", "n5")
	stop()
	cancel()
	<-done

	m := w.start(fakeWith(), dir)
	eventually(t, "the cached peer is dropped", func() bool { return len(m.Machines()) == 0 })
}
