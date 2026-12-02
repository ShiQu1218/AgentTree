package llmapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// withRoot is an llm offer that also names the server root, as the lmstudio plugin publishes.
func withRoot(ref graph.Ref, root, model string, contextLength any) resolve.Input {
	o := map[string]any{"apiBase": root + "/v1", "apiRoot": root, "model": model}
	if contextLength != nil {
		o["contextLength"] = contextLength
	}
	raw, _ := json.Marshal(o)
	return resolve.Input{Ref: ref, Offer: raw}
}

// fakeLMStudio mocks LM Studio's REST v1 (or only v0): a model list, load and unload, and
// the OpenAI routes, which it records.
type fakeLMStudio struct {
	*httptest.Server
	got   chan seen
	lists atomic.Int32
	delay time.Duration // how long a load takes
	gate  chan struct{} // when set, a stream sends its first event and waits for it to close

	mu      sync.Mutex
	models  []string        // downloaded chat models, in list order
	loaded  map[string]bool // loaded instance IDs (= keys here)
	actions []string        // "load <model> <ctx>" and "unload <id>", in order
}

func newFakeLMStudio(t *testing.T, v1 bool, models []string, loaded ...string) *fakeLMStudio {
	t.Helper()
	f := &fakeLMStudio{got: make(chan seen, 64), models: models, loaded: map[string]bool{}}
	for _, id := range loaded {
		f.loaded[id] = true
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve(v1)))
	t.Cleanup(f.Close)
	t.Cleanup(proxyTransport.CloseIdleConnections)
	return f
}

func (f *fakeLMStudio) serve(v1 bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case v1 && r.URL.Path == "/api/v1/models":
			f.lists.Add(1)
			list := []map[string]any{{"type": "embedding", "key": "nomic-embed", "loaded_instances": []any{}}}
			for _, id := range f.models {
				inst := []any{}
				if f.loaded[id] {
					inst = append(inst, map[string]string{"id": id})
				}
				list = append(list, map[string]any{"type": "llm", "key": id, "loaded_instances": inst})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
		case !v1 && r.URL.Path == "/api/v0/models":
			f.lists.Add(1)
			list := []map[string]string{{"id": "nomic-embed", "type": "embeddings", "state": "not-loaded"}}
			for i, id := range f.models {
				list = append(list, map[string]string{"id": id, "type": []string{"llm", "vlm"}[i%2], "state": "not-loaded"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": list})
		case v1 && r.URL.Path == "/api/v1/models/load":
			var req struct {
				Model         string
				ContextLength int `json:"context_length"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.mu.Unlock()
			time.Sleep(f.delay)
			f.mu.Lock()
			f.actions = append(f.actions, "load "+req.Model+" "+itoa(req.ContextLength))
			f.loaded[req.Model] = true
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "llm", "instance_id": req.Model, "status": "loaded"})
		case v1 && r.URL.Path == "/api/v1/models/unload":
			var req struct {
				InstanceID string `json:"instance_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.actions = append(f.actions, "unload "+req.InstanceID)
			delete(f.loaded, req.InstanceID)
			_ = json.NewEncoder(w).Encode(map[string]string{"instance_id": req.InstanceID})
		case strings.HasPrefix(r.URL.Path, "/api/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"unknown route"}`)
		default:
			body, _ := io.ReadAll(r.Body)
			f.got <- seen{method: r.Method, path: r.URL.Path, body: body}
			if strings.Contains(string(body), `"stream":true`) {
				w.Header().Set("Content-Type", "text/event-stream")
				if gate := f.gate; gate != nil {
					_, _ = io.WriteString(w, "data: {}\n\n")
					w.(http.Flusher).Flush()
					f.mu.Unlock()
					<-gate
					f.mu.Lock()
					var obj struct{ Model string }
					_ = json.Unmarshal(body, &obj)
					f.actions = append(f.actions, "stream end "+obj.Model)
					_, _ = io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				_, _ = io.WriteString(w, "data: {}\n\ndata: [DONE]\n\n")
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// took returns the load and unload actions so far and forgets them.
func (f *fakeLMStudio) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.actions
	f.actions = nil
	return out
}

func (f *fakeLMStudio) isLoaded(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loaded[id]
}

func modelIDs(t *testing.T, body []byte) []string {
	t.Helper()
	var list struct{ Data []modelObject }
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("models: %v: %s", err, body)
	}
	ids := make([]string, len(list.Data))
	for i, mo := range list.Data {
		ids[i] = mo.ID
	}
	return ids
}

func upstreamModel(t *testing.T, s seen) string {
	t.Helper()
	var obj struct{ Model string }
	if err := json.Unmarshal(s.body, &obj); err != nil {
		t.Fatalf("upstream body: %s", s.body)
	}
	return obj.Model
}

// chatOK sends a chat for model and checks it reached the LLM under that name.
func chatOK(t *testing.T, base, key string, f *fakeLMStudio, model string) {
	t.Helper()
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat(model))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("chat %s: %d %s", model, res.StatusCode, body)
	}
	if s := next(t, f.got); s.path != "/v1/chat/completions" || upstreamModel(t, s) != model {
		t.Fatalf("upstream got %s model %q, want %q", s.path, upstreamModel(t, s), model)
	}
}

var downloaded = []string{"qwen3-8b", "gemma-3-12b", "phi-4"}

func TestModelsListsEveryDownloadedLLM(t *testing.T) {
	for _, v1 := range []bool{true, false} {
		m := newTestManager(t, "", "")
		f := newFakeLMStudio(t, v1, downloaded)
		base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
		res, body := send(t, http.MethodGet, base+"/v1/models", key, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("v1=%v status %d: %s", v1, res.StatusCode, body)
		}
		// The wired model keeps its place; every other downloaded LLM follows, embeddings never.
		if ids := modelIDs(t, body); !slices.Equal(ids, []string{"default", "qwen3-8b", "gemma-3-12b", "phi-4"}) {
			t.Fatalf("v1=%v ids = %v", v1, ids)
		}
		if res, body := send(t, http.MethodGet, base+"/v1/models/phi-4", key, nil); res.StatusCode != http.StatusOK {
			t.Fatalf("v1=%v model lookup %d: %s", v1, res.StatusCode, body)
		}
		res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("nomic-embed"))
		openAIError(t, res, body, http.StatusNotFound)
	}
}

func TestLoadsOnDemandAndUnloadsOnlyWhatItLoaded(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded, "qwen3-8b") // the user loaded qwen3-8b by hand
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", "32768"))

	chatOK(t, base, key, f, "qwen3-8b") // loaded already: used as it is
	if got := f.took(); len(got) != 0 {
		t.Fatalf("actions for a loaded model: %v", got)
	}
	chatOK(t, base, key, f, "gemma-3-12b")
	if got := f.took(); !slices.Equal(got, []string{"load gemma-3-12b 32768"}) {
		t.Fatalf("first on-demand load: %v", got)
	}
	chatOK(t, base, key, f, "gemma-3-12b") // still loaded: nothing to do
	chatOK(t, base, key, f, "phi-4")
	if got := f.took(); !slices.Equal(got, []string{"unload gemma-3-12b", "load phi-4 32768"}) {
		t.Fatalf("switch: %v", got)
	}
	if res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default")); res.StatusCode != http.StatusOK {
		t.Fatalf("default: %d %s", res.StatusCode, body)
	}
	if s := next(t, f.got); upstreamModel(t, s) != "qwen3-8b" { // the user's model: no load, no unload
		t.Fatalf("default went to %q", upstreamModel(t, s))
	}
	if got := f.took(); len(got) != 0 || !f.isLoaded("qwen3-8b") {
		t.Fatalf("default: %v, user model loaded %v", got, f.isLoaded("qwen3-8b"))
	}

	// A restarted daemon still knows which model it loaded.
	m.Shutdown()
	m2, err := New(context.Background(), m.keys.path[:len(m.keys.path)-len(keyFile)], testReserved, func() string { return "" }, func() string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	m2.allowEphemeralPort, m2.self = true, "m1"
	t.Cleanup(m2.Shutdown)
	base, key = startNode(t, m2, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	chatOK(t, base, key, f, "gemma-3-12b")
	if got := f.took(); !slices.Equal(got, []string{"unload phi-4", "load gemma-3-12b 0"}) {
		t.Fatalf("after restart: %v", got)
	}
	if !f.isLoaded("qwen3-8b") {
		t.Fatal("the user's model was unloaded")
	}
}

func TestWithoutRESTItOnlyListsAndForwards(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, false, downloaded)
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	chatOK(t, base, key, f, "phi-4") // LM Studio's just-in-time loading takes it from here
	if got := f.took(); len(got) != 0 {
		t.Fatalf("actions without REST v1: %v", got)
	}
}

func TestCatalogIsCachedAndRefreshedForUnknownModels(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	send(t, http.MethodGet, base+"/v1/models", key, nil)
	send(t, http.MethodGet, base+"/v1/models", key, nil)
	if n := f.lists.Load(); n != 1 {
		t.Fatalf("catalog fetched %d times within its lifetime, want 1", n)
	}
	m.mu.Lock()
	m.instances["n1"].wires[refA].catalogAt = time.Time{} // expire it
	m.mu.Unlock()
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("not-downloaded"))
	openAIError(t, res, body, http.StatusNotFound)
	if n := f.lists.Load(); n != 2 {
		t.Fatalf("an unknown model with a stale catalog fetched it %d times in all, want 2", n)
	}
}

func TestWireWithoutCatalogStillServes(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, nil) // answers JSON everywhere, including /api/v1/models
	base, key := startNode(t, m, "n1", nil, online(refA, llm.URL+"/v1", "m"))
	res, body := send(t, http.MethodGet, base+"/v1/models", key, nil)
	if ids := modelIDs(t, body); res.StatusCode != http.StatusOK || !slices.Equal(ids, []string{"default", "m"}) {
		t.Fatalf("ids = %v", ids)
	}
	none(t, got) // no apiRoot, no catalog request
}

func shortKeepAlive(t *testing.T) {
	old := keepAliveInterval
	keepAliveInterval = 20 * time.Millisecond
	t.Cleanup(func() { keepAliveInterval = old })
}

func TestStreamKeepAliveWhileModelLoads(t *testing.T) {
	shortKeepAlive(t)
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	f.delay = 150 * time.Millisecond
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key,
		strings.NewReader(`{"model":"phi-4","stream":true,"messages":[]}`))
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d, Content-Type %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if s := string(body); !strings.HasPrefix(s, ": keep-alive\n\n") || !strings.HasSuffix(s, "data: {}\n\ndata: [DONE]\n\n") {
		t.Fatalf("body = %q", s)
	}
}

func TestStreamKeepAliveThenBackendError(t *testing.T) {
	shortKeepAlive(t)
	m := newTestManager(t, "", "")
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond) // a slow prefill, then a failure
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"context too long"}}`)
	}))
	t.Cleanup(llm.Close)
	t.Cleanup(proxyTransport.CloseIdleConnections)
	base, key := startNode(t, m, "n1", nil, online(refA, llm.URL+"/v1", "m"))
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key,
		strings.NewReader(`{"model":"m","stream":true,"messages":[]}`))
	want := ": keep-alive\n\n"
	if s := string(body); res.StatusCode != http.StatusOK || !strings.HasPrefix(s, want) ||
		!strings.HasSuffix(s, `data: {"error":{"message":"context too long"}}`+"\n\n") {
		t.Fatalf("status %d body %q", res.StatusCode, s)
	}
}

func TestNoKeepAliveWithoutStream(t *testing.T) {
	shortKeepAlive(t)
	m := newTestManager(t, "", "")
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(llm.Close)
	t.Cleanup(proxyTransport.CloseIdleConnections)
	base, key := startNode(t, m, "n1", nil, online(refA, llm.URL+"/v1", "m"))
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("m"))
	if res.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("status %d body %q", res.StatusCode, body)
	}
}
