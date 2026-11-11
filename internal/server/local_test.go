package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/metrics"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

const self = "nSELF"

const loadBody = `{"type":"load","title":"Load","position":{"x":1,"y":2},"inputs":{"host":[{"machine":"nSELF","node":"computer","port":"host"}]}}`

type fixture struct {
	t     *testing.T
	srv   *httptest.Server
	store *store.Store
}

func newFixture(t *testing.T, edit func(*Options)) *fixture {
	t.Helper()
	st, err := store.Open(t.TempDir(), self, "alpha", graph.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Store: st, Info: func() Info {
		return Info{ID: self, Name: "alpha", DNSName: "alpha.example.ts.net", OS: "windows", Version: "test", Protocol: Protocol}
	}}
	if edit != nil {
		edit(&o)
	}
	srv := httptest.NewServer(New(o))
	t.Cleanup(srv.Close)
	return &fixture{t: t, srv: srv, store: st}
}

func (f *fixture) do(method, path, body string) (int, []byte) {
	f.t.Helper()
	req, _ := http.NewRequest(method, f.srv.URL+path, strings.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func errCode(t *testing.T, raw []byte) string {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Error.Message == "" {
		t.Fatalf("error body %q: %v", raw, err)
	}
	return body.Error.Code
}

// stream reads events from path until the test ends.
func (f *fixture) stream(path string) <-chan event.Event {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", f.srv.URL+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		f.t.Fatalf("stream status = %d, type = %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	ch := make(chan event.Event, 64)
	go func() {
		defer res.Body.Close()
		_ = event.Read(res.Body, time.Minute, func(e event.Event) { ch <- e })
		close(ch)
	}()
	return ch
}

func nextEvent(t *testing.T, ch <-chan event.Event, typ string) event.Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed while waiting for %q", typ)
			}
			if e.Type == typ {
				return e
			}
		case <-deadline:
			t.Fatalf("no %q event", typ)
		}
	}
}

func TestInfo(t *testing.T) {
	f := newFixture(t, nil)
	status, raw := f.do("GET", "/api/v1/local/info", "")
	var info map[string]any
	_ = json.Unmarshal(raw, &info)
	if status != 200 || info["protocol"] != float64(Protocol) || info["id"] != self || info["dnsName"] != "alpha.example.ts.net" {
		t.Fatalf("status = %d, info = %v", status, info)
	}
}

func TestCreateListPatchDelete(t *testing.T) {
	f := newFixture(t, nil)
	status, raw := f.do("POST", "/api/v1/local/nodes", loadBody)
	var created graph.Node
	_ = json.Unmarshal(raw, &created)
	if status != 201 || len(created.ID) != 16 || created.Position.X != 1 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	status, raw = f.do("GET", "/api/v1/local/nodes", "")
	var nodes []graph.Node
	_ = json.Unmarshal(raw, &nodes)
	if status != 200 || len(nodes) != 2 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	status, raw = f.do("PATCH", "/api/v1/local/nodes/"+created.ID, `{"title":"GPU"}`)
	var patched graph.Node
	_ = json.Unmarshal(raw, &patched)
	if status != 200 || patched.Title != "GPU" || patched.Position.X != 1 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	if status, _ = f.do("DELETE", "/api/v1/local/nodes/"+created.ID, ""); status != 204 {
		t.Fatalf("delete status = %d", status)
	}
	status, raw = f.do("DELETE", "/api/v1/local/nodes/"+created.ID, "")
	if status != 404 || errCode(t, raw) != "not_found" {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

func TestRejectedBodies(t *testing.T) {
	f := newFixture(t, nil)
	cases := map[string]string{
		"unknown type":  strings.Replace(loadBody, `"load"`, `"engine"`, 1),
		"unknown field": strings.Replace(loadBody, `{"type"`, `{"x":1,"type"`, 1),
		"not json":      "nope",
		"two values":    loadBody + loadBody,
		"too large":     `{"type":"load","title":"` + strings.Repeat("a", 70<<10) + `"}`,
	}
	for name, body := range cases {
		status, raw := f.do("POST", "/api/v1/local/nodes", body)
		if status != 400 || errCode(t, raw) != "invalid" {
			t.Errorf("%s: status = %d, body = %.80s", name, status, raw)
		}
	}
	if got := f.store.List(); len(got) != 1 {
		t.Fatalf("a rejected body created a node: %+v", got)
	}
	status, raw := f.do("PATCH", "/api/v1/local/nodes/computer", `{"title":""}`)
	if status != 400 || errCode(t, raw) != "invalid" {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

func TestClientCannotChooseID(t *testing.T) {
	f := newFixture(t, nil)
	status, raw := f.do("POST", "/api/v1/local/nodes", strings.Replace(loadBody, `{"type"`, `{"id":"computer","type"`, 1))
	var created graph.Node
	_ = json.Unmarshal(raw, &created)
	if status != 201 || created.ID == "computer" {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

func TestDeleteComputer(t *testing.T) {
	f := newFixture(t, nil)
	status, raw := f.do("DELETE", "/api/v1/local/nodes/computer", "")
	if status != 409 || errCode(t, raw) != "protected" {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

func TestEventsStream(t *testing.T) {
	f := newFixture(t, nil)
	ch := f.stream("/api/v1/local/events")
	var snap struct{ Nodes []graph.Node }
	_ = json.Unmarshal(nextEvent(t, ch, "snapshot").Data, &snap)
	if len(snap.Nodes) != 1 || snap.Nodes[0].ID != "computer" {
		t.Fatalf("snapshot = %+v", snap)
	}
	_, raw := f.do("POST", "/api/v1/local/nodes", loadBody)
	var created graph.Node
	_ = json.Unmarshal(raw, &created)
	var up struct{ Node graph.Node }
	_ = json.Unmarshal(nextEvent(t, ch, "node").Data, &up)
	if up.Node.ID != created.ID {
		t.Fatalf("node event = %+v", up)
	}
	f.do("DELETE", "/api/v1/local/nodes/"+created.ID, "")
	var del struct{ ID string }
	_ = json.Unmarshal(nextEvent(t, ch, "node.deleted").Data, &del)
	if del.ID != created.ID {
		t.Fatalf("delete event = %+v", del)
	}
}

func TestEventsPing(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.Ping = 20 * time.Millisecond })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", f.srv.URL+"/api/v1/local/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var seen bytes.Buffer
	buf := make([]byte, 4096)
	for !strings.Contains(seen.String(), ": ping") {
		n, err := res.Body.Read(buf)
		seen.Write(buf[:n])
		if err != nil {
			t.Fatalf("no ping before the stream ended: %v (%q)", err, seen.String())
		}
	}
}

func TestUnknownAPIPath(t *testing.T) {
	f := newFixture(t, nil)
	status, raw := f.do("GET", "/api/v1/nope", "")
	if status != 404 || errCode(t, raw) != "not_found" {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
}

type fakeMetrics struct{ ch chan metrics.Snapshot }

func (f fakeMetrics) Subscribe() (<-chan metrics.Snapshot, func()) { return f.ch, func() {} }

func TestEventsMetrics(t *testing.T) {
	src := fakeMetrics{ch: make(chan metrics.Snapshot, 1)}
	f := newFixture(t, func(o *Options) { o.Metrics = src })
	ch := f.stream("/api/v1/local/events")
	nextEvent(t, ch, "snapshot")
	cpu := 37.0
	src.ch <- metrics.Snapshot{CPUPercent: &cpu}
	var got metrics.Snapshot
	_ = json.Unmarshal(nextEvent(t, ch, "metrics").Data, &got)
	if got.CPUPercent == nil || *got.CPUPercent != 37 {
		t.Fatalf("metrics = %+v", got)
	}
}

func TestSecretFieldsNeverLeaveStore(t *testing.T) {
	types := graph.Builtins()
	types["test.secret"] = graph.Type{Name: "test.secret", Title: "Secret", Fields: []graph.Field{{Name: "key", Widget: "text", Secret: true}, {Name: "label", Widget: "text"}}}
	st, err := store.Open(t.TempDir(), self, "Computer", types)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, func(o *Options) { o.Store = st; o.Types = fixedTypes(graph.SortedTypes(types)) })
	ch := f.stream("/api/v1/local/events")
	nextEvent(t, ch, "snapshot")
	status, raw := f.do("POST", "/api/v1/local/nodes", `{"type":"test.secret","title":"Secret","fields":{"key":"top-secret","label":"visible"}}`)
	if status != 201 {
		t.Fatalf("create %d: %s", status, raw)
	}
	var n graph.Node
	json.Unmarshal(raw, &n)
	check := func(raw []byte) {
		t.Helper()
		if strings.Contains(string(raw), "top-secret") || !strings.Contains(string(raw), `"secretSet":["key"]`) || !strings.Contains(string(raw), `"key":""`) {
			t.Fatalf("not redacted: %s", raw)
		}
	}
	check(raw)
	check(nextEvent(t, ch, "node").Data)
	_, raw = f.do("GET", "/api/v1/local/nodes", "")
	check(raw)
	snapshot := f.stream("/api/v1/local/events")
	check(nextEvent(t, snapshot, "snapshot").Data)
	_, raw = f.do("PATCH", "/api/v1/local/nodes/"+n.ID, `{"fields":{"label":"changed"}}`)
	check(raw)
	stored, _ := st.Get(n.ID)
	if stored.Fields["key"] != "top-secret" {
		t.Fatal("runtime lost secret")
	}
}

func TestInfoReportsCorruptStore(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nodes.json"), []byte("broken"), 0600)
	st, err := store.Open(dir, self, "Computer", graph.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, func(o *Options) { o.Store = st })
	status, raw := f.do("GET", "/api/v1/local/info", "")
	if status != 200 || !strings.Contains(string(raw), `"warnings":[`) || !strings.Contains(string(raw), "nodes.corrupt-") {
		t.Fatalf("info %d: %s", status, raw)
	}
}

func TestSecretDefaultsAndRemovedFields(t *testing.T) {
	typ := graph.Type{Name: "test.secret", Fields: []graph.Field{{Name: "key", Secret: true, Default: "default-secret"}, {Name: "label"}}}
	s := &server{o: Options{Types: fixedTypes{typ}}}
	for _, tt := range []struct {
		name   string
		types  fixedTypes
		fields map[string]any
	}{
		{"default", fixedTypes{typ}, map[string]any{"label": "public"}},
		{"removed field", fixedTypes{{Name: "test.secret"}}, map[string]any{"key": "old-secret"}},
		{"removed plugin", fixedTypes{}, map[string]any{"key": "old-secret"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s.o.Types = tt.types
			n := graph.Node{Type: "test.secret", Fields: tt.fields}
			out := s.publicNode(n)
			if len(out.SecretSet) != 1 || out.SecretSet[0] != "key" || out.Fields["key"] != "" {
				t.Fatalf("unmasked: %+v", out)
			}
			if tt.fields["key"] == "" {
				t.Fatal("mutated store fields")
			}
		})
	}
	s.o.Types = fixedTypes{typ}
	if s.publicTypes()[0].Fields[0].Default != "" || typ.Fields[0].Default != "default-secret" {
		t.Fatal("type default not safely redacted")
	}
}
