package tunnel

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
	"github.com/ShiQu1218/AgentTree/internal/testport"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	types := graph.Builtins()
	types["test.agent"] = graph.Type{Name: "test.agent", Title: "Agent", Inputs: []graph.Port{{Name: "llm", Type: "llm"}}}
	st, err := store.Open(t.TempDir(), "A", "Computer", types)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func proxyTo(t *testing.T, raw string) http.Handler {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	p := httputil.NewSingleHostReverseProxy(u)
	p.FlushInterval = -1
	return p
}

func TestPublishDeliverAndRevoke(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer engine" || r.Header.Get("Cookie") != "" {
			t.Errorf("engine request: %s %v", r.URL, r.Header)
		}
		_, _ = io.WriteString(w, "model")
	}))
	defer engine.Close()
	ref := graph.Ref{Machine: "B", Node: "engine", Port: "llm"}
	st := testStore(t)
	agent, err := st.Create(graph.Node{Type: "test.agent", Title: "Agent", Inputs: map[string][]graph.Ref{"llm": {ref}}})
	if err != nil {
		t.Fatal(err)
	}
	b := New("B", testStore(t), "", nil)
	provider := httptest.NewServer(http.HandlerFunc(b.Provider))
	defer provider.Close()
	a := New("A", st, "http://127.0.0.1:12345", func(machine string) (http.Handler, bool) {
		if machine != "B" {
			t.Fatalf("machine: %s", machine)
		}
		return proxyTo(t, provider.URL), true
	})
	consumer := httptest.NewServer(http.HandlerFunc(a.Consumer))
	defer consumer.Close()
	outputs := map[string]resolve.Output{"llm": {Type: "llm", Value: json.RawMessage(`{"api":{"$tunnel":"` + engine.URL + `/v1"},"number":9007199254740993}`)}}
	pub := b.Publish("engine", outputs)
	if strings.Contains(string(pub["llm"].Value), "127.0.0.1") {
		t.Fatal("local address leaked")
	}
	if !strings.Contains(string(pub["llm"].Value), "9007199254740993") {
		t.Fatal("JSON number lost precision")
	}
	if string(b.Publish("engine", outputs)["llm"].Value) != string(pub["llm"].Value) {
		t.Fatal("provider id changed")
	}
	d := resolve.Delivery{Ref: ref, To: agent.ID, Port: graph.Port{Name: "llm"}, Value: pub["llm"].Value}
	local := b.Deliver(d)
	if !strings.Contains(string(local), engine.URL+"/v1") {
		t.Fatalf("local offer: %s", local)
	}
	delivered := a.Deliver(d)
	var offer struct {
		API string `json:"api"`
	}
	if err := json.Unmarshal(delivered, &offer); err != nil {
		t.Fatal(err)
	}
	path := strings.TrimPrefix(offer.API, "http://127.0.0.1:12345")
	request := func(path string, want int) {
		t.Helper()
		req, _ := http.NewRequest("GET", consumer.URL+path, nil)
		req.Header.Set("Authorization", "Bearer engine")
		req.Header.Set("Cookie", "agenttree_token=private")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			raw, _ := io.ReadAll(res.Body)
			t.Fatalf("%s: %d %s", path, res.StatusCode, raw)
		}
	}
	request(path+"/models", 200)
	if _, err := st.Update(agent.ID, store.Patch{Inputs: map[string][]graph.Ref{"llm": {}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Update(agent.ID, store.Patch{Inputs: map[string][]graph.Ref{"llm": {ref}}}); err != nil {
		t.Fatal(err)
	}
	request(path+"/models", 404)
	delivered = a.Deliver(d)
	if err := json.Unmarshal(delivered, &offer); err != nil {
		t.Fatal(err)
	}
	path = strings.TrimPrefix(offer.API, "http://127.0.0.1:12345")
	request(path+"/models", 200)
	request("/t/unknown/models", 404)
	for _, suffix := range []string{"/../models", "/%2e%2e/models", "/%252e%252e/models", "/http://evil/", "/%5cmodels"} {
		request(path+suffix, 400)
	}
	b.Publish("engine", nil)
	request(path+"/models", 404)
	pub = b.Publish("engine", outputs)
	d.Value = pub["llm"].Value
	delivered = a.Deliver(d)
	if err := json.Unmarshal(delivered, &offer); err != nil {
		t.Fatal(err)
	}
	request(path+"/models", 404)
	path = strings.TrimPrefix(offer.API, "http://127.0.0.1:12345")
	request(path+"/models", 200)
	for i := 0; i < 80; i++ {
		title := fmt.Sprintf("Agent %d", i)
		if _, err := st.Update(agent.ID, store.Patch{Title: &title}); err != nil {
			t.Fatal(err)
		}
	}
	request(path+"/models", 404)
	delivered = a.Deliver(d)
	if err := json.Unmarshal(delivered, &offer); err != nil {
		t.Fatal(err)
	}
	path = strings.TrimPrefix(offer.API, "http://127.0.0.1:12345")
	request(path+"/models", 200)
	if err := st.Delete(agent.ID); err != nil {
		t.Fatal(err)
	}
	request(path+"/models", 404)
}

func TestProviderPinsDestination(t *testing.T) {
	m := New("B", testStore(t), "", nil)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "agenttree_token=overwrite")
		_, _ = io.WriteString(w, r.Host+" "+r.URL.Path)
	}))
	defer engine.Close()
	out := m.Publish("node", map[string]resolve.Output{"x": {Value: json.RawMessage(`{"$tunnel":"` + engine.URL + `/v1"}`)}})
	var marker struct {
		Tunnel struct{ Machine, ID string } `json:"$tunnel"`
	}
	_ = json.Unmarshal(out["x"].Value, &marker)
	path := ProviderPrefix + marker.Tunnel.ID + "/models"
	for _, target := range []string{path + "/../other", path + "/%252e%252e/other", path + "/%" + strings.Repeat("25", 100) + "2e/other", "http://evil.example" + path} {
		rec := httptest.NewRecorder()
		m.Provider(rec, httptest.NewRequest("GET", target, nil))
		if rec.Code != 400 {
			t.Fatalf("%s: %d", target, rec.Code)
		}
	}
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "evil.example:99"
	rec := httptest.NewRecorder()
	m.Provider(rec, req)
	if rec.Code != 200 || rec.Body.String() != strings.TrimPrefix(engine.URL, "http://")+" /v1/models" {
		t.Fatalf("destination changed: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Set-Cookie") != "" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("unsafe response: %v", rec.Header())
	}
}

func TestRejectTargets(t *testing.T) {
	m := New("B", testStore(t), "", nil)
	for _, target := range []string{"http://example.com:80", "http://127.0.0.2:80", "https://127.0.0.1:80", "http://127.0.0.1", "http://localhost:0", "http://user@localhost:80", "http://localhost:80/#x", "http://localhost:80/?q=x", "http://localhost:80/../secret"} {
		t.Run(target, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"$tunnel": target})
			out := m.Publish("engine", map[string]resolve.Output{"llm": {Value: raw}})
			if len(out) != 0 {
				t.Fatalf("published: %s", out["llm"].Value)
			}
		})
	}
}

func TestLocalhostIPv6(t *testing.T) {
	if l, err := net.Listen("tcp6", "[::1]:0"); err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	} else {
		l.Close()
	}
	// Not an ephemeral port: the kernel may give that number to another socket on 127.0.0.1,
	// and "localhost" would then reach it instead of this engine.
	port := testport.Free(t, "127.0.0.1", "::1")
	listener, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	engine := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "IPv6") }))
	_ = engine.Listener.Close()
	engine.Listener = listener
	engine.Start()
	defer engine.Close()
	target := "http://localhost:" + strconv.Itoa(port)
	m := New("B", testStore(t), "", nil)
	out := m.Publish("node", map[string]resolve.Output{"x": {Value: json.RawMessage(`{"$tunnel":"` + target + `"}`)}})
	var marker struct {
		Tunnel struct{ ID string } `json:"$tunnel"`
	}
	_ = json.Unmarshal(out["x"].Value, &marker)
	rec := httptest.NewRecorder()
	m.Provider(rec, httptest.NewRequest("GET", ProviderPrefix+marker.Tunnel.ID+"/", nil))
	if rec.Code != 200 || rec.Body.String() != "IPv6" {
		t.Fatalf("localhost: %d %s", rec.Code, rec.Body.String())
	}
}

func TestExportedPathHelpersAndLongHeaderWait(t *testing.T) {
	if !SafePath("/v1/chat/completions") || SafePath("/v1/%2e%2e/admin") || SafePath("/v1/%252e%252e/admin") {
		t.Fatal("SafePath")
	}
	if LocalURL("http://127.0.0.1:1234/v1") == nil || LocalURL("http://169.254.169.254:80/latest") != nil {
		t.Fatal("LocalURL")
	}
	// Remote LLM prefill may take minutes before the first response header.
	if transport.ResponseHeaderTimeout != 10*time.Minute {
		t.Fatalf("ResponseHeaderTimeout = %v", transport.ResponseHeaderTimeout)
	}
}
