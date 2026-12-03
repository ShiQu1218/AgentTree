package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

// fakePeers is one online peer "nB" backed by handler.
type fakePeers struct {
	events  chan event.Event
	handler http.Handler
}

func (p *fakePeers) Machines() []Machine {
	return []Machine{{ID: "nB", Name: "beta", State: "online", Version: "test", Protocol: Protocol}}
}
func (p *fakePeers) Subscribe() (<-chan event.Event, func()) { return p.events, func() {} }
func (p *fakePeers) Forward(machine string) (http.Handler, bool) {
	return p.handler, machine == "nB" && p.handler != nil
}

func withPeers(p *fakePeers) func(*Options) { return func(o *Options) { o.Peers = p } }

func TestMachinesListsSelfFirst(t *testing.T) {
	f := newFixture(t, withPeers(&fakePeers{}))
	status, raw := f.do("GET", "/api/v1/machines", "")
	var list []Machine
	_ = json.Unmarshal(raw, &list)
	if status != 200 || len(list) != 2 || list[0].ID != self || !list[0].Self || list[0].State != "online" || list[1].ID != "nB" || list[1].Self {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

func TestMachinesWithoutPeers(t *testing.T) {
	f := newFixture(t, nil)
	status, raw := f.do("GET", "/api/v1/machines", "")
	var list []Machine
	_ = json.Unmarshal(raw, &list)
	if status != 200 || len(list) != 1 || !list[0].Self {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

func TestEventsMergesLocalAndPeers(t *testing.T) {
	peers := &fakePeers{events: make(chan event.Event, 4)}
	f := newFixture(t, withPeers(peers))
	ch := f.stream("/api/v1/events")

	var list []Machine
	_ = json.Unmarshal(nextEvent(t, ch, "machines").Data, &list)
	if len(list) != 2 || !list[0].Self {
		t.Fatalf("first machines event = %+v", list)
	}
	if e := nextEvent(t, ch, "snapshot"); e.Machine != self {
		t.Fatalf("local snapshot machine = %q", e.Machine)
	}
	relayed := event.New("node", map[string]string{"x": "y"})
	relayed.Machine = "nB"
	peers.events <- relayed
	if e := nextEvent(t, ch, "node"); e.Machine != "nB" {
		t.Fatalf("relayed event = %+v", e)
	}
	// A peer list from the mesh is replaced by the full list including this machine.
	peers.events <- event.New("machines", []Machine{})
	_ = json.Unmarshal(nextEvent(t, ch, "machines").Data, &list)
	if len(list) != 2 || list[0].ID != self {
		t.Fatalf("rewritten machines event = %+v", list)
	}
}

func TestWriteToSelf(t *testing.T) {
	f := newFixture(t, withPeers(&fakePeers{}))
	status, raw := f.do("POST", "/api/v1/m/"+self+"/nodes", loadBody)
	if status != 201 || len(f.store.List()) != 2 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	var created struct{ ID string }
	_ = json.Unmarshal(raw, &created)
	if status, _ = f.do("PATCH", "/api/v1/m/"+self+"/nodes/"+created.ID, `{"title":"x"}`); status != 200 {
		t.Fatalf("patch status = %d", status)
	}
	if status, _ = f.do("DELETE", "/api/v1/m/"+self+"/nodes/"+created.ID, ""); status != 204 {
		t.Fatalf("delete status = %d", status)
	}
}

func TestWriteToOfflinePeer(t *testing.T) {
	for _, opt := range []func(*Options){nil, withPeers(&fakePeers{})} {
		f := newFixture(t, opt)
		status, raw := f.do("POST", "/api/v1/m/nZ/nodes", loadBody)
		if status != 502 || errCode(t, raw) != "offline" {
			t.Fatalf("status = %d, body = %s", status, raw)
		}
	}
}

func TestForwardRewritesPathAndStripsCredentials(t *testing.T) {
	var got *http.Request
	peers := &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})}
	f := newFixture(t, withPeers(peers))
	req, _ := http.NewRequest("DELETE", f.srv.URL+"/api/v1/m/nB/nodes/abc", strings.NewReader(""))
	req.Header.Set("Origin", "http://127.0.0.1:7717")
	req.Header.Set("Authorization", "Bearer secret")
	req.AddCookie(&http.Cookie{Name: "agenttree_token", Value: "secret"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 || got == nil {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if got.URL.Path != "/api/v1/local/nodes/abc" {
		t.Fatalf("path = %q", got.URL.Path)
	}
	for _, h := range []string{"Origin", "Cookie", "Authorization"} {
		if got.Header.Get(h) != "" {
			t.Errorf("%s header reached the peer", h)
		}
	}
}

func TestForwardRejectsOddNodeID(t *testing.T) {
	called := false
	peers := &fakePeers{handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })}
	f := newFixture(t, withPeers(peers))
	rec := httptest.NewRecorder()
	New(Options{Store: f.store, Info: func() Info { return Info{ID: self} }, Peers: peers}).
		ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/m/nB/nodes/..%2F..%2Finfo", nil))
	if called || rec.Code != 400 {
		t.Fatalf("called = %v, status = %d", called, rec.Code)
	}
}

func TestForwardScreenRoutesAndNoRemoteScreenSettings(t *testing.T) {
	var seenPaths []string
	var seenHeaders []http.Header
	peers := &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		seenHeaders = append(seenHeaders, r.Header.Clone())
		w.WriteHeader(http.StatusNoContent)
	})}
	f := newFixture(t, withPeers(peers))
	for _, tc := range []struct {
		in, want string
	}{
		{"/api/v1/m/nB/screen/ws", "/api/v1/local/screen/ws"},
		{"/api/v1/m/nB/screen/stream/ws", "/api/v1/local/screen/stream/ws"},
		{"/api/v1/m/nB/screen/video/ws?width=3840&height=2160&fps=60", "/api/v1/local/screen/video/ws"},
		{"/api/v1/m/nB/screen/control/ws", "/api/v1/local/screen/control/ws"},
	} {
		req, _ := http.NewRequest("GET", f.srv.URL+tc.in, nil)
		req.Header.Set("Authorization", "Bearer secret")
		req.AddCookie(&http.Cookie{Name: "agenttree_token", Value: "secret"})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s status = %d", tc.in, res.StatusCode)
		}
		gotPath := seenPaths[len(seenPaths)-1]
		if gotPath != tc.want {
			t.Fatalf("%s forwarded to %q, want %q", tc.in, gotPath, tc.want)
		}
		hdr := seenHeaders[len(seenHeaders)-1]
		for _, h := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site"} {
			if hdr.Get(h) != "" {
				t.Fatalf("%s leaked %s header", tc.in, h)
			}
		}
	}

	// Screen settings must never have a /m/{machine} route.
	status, _ := f.do("PATCH", "/api/v1/m/nB/screen/settings", `{"allowScreenControl":true}`)
	if status != http.StatusNotFound {
		t.Fatalf("remote screen settings status = %d, want 404", status)
	}
}

func TestNodeLimitIsABadRequest(t *testing.T) {
	w := httptest.NewRecorder()
	fail(w, store.ErrNodeLimit)
	if w.Code != http.StatusBadRequest || errCode(t, w.Body.Bytes()) != "node_limit" || !strings.Contains(w.Body.String(), "nodes") {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
}

func TestSizeLimitIsABadRequest(t *testing.T) {
	w := httptest.NewRecorder()
	fail(w, store.ErrSizeLimit)
	if w.Code != http.StatusBadRequest || errCode(t, w.Body.Bytes()) != "node_limit" || !strings.Contains(w.Body.String(), "too much") {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
}
