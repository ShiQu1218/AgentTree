package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

// llmTypes registers test.llm, an engine that publishes an OpenAI-compatible LLM like the
// lmstudio and strata plugins do.
func llmTypes(apiBase string) func(context.Context, Core) error {
	return func(_ context.Context, c Core) error {
		typ := graph.Type{Name: "test.llm", Title: "LLM", Plugin: "test", Outputs: []graph.Port{{Name: "llm", Type: "llm"}}}
		return c.Registry.Register(typ, resolve.RuntimeFunc(func(context.Context, resolve.Request) (resolve.Result, error) {
			raw, _ := json.Marshal(map[string]any{"apiBase": map[string]string{"$tunnel": apiBase}, "model": "remote-qwen"})
			return resolve.Result{Outputs: map[string]json.RawMessage{"llm": raw}}, nil
		}))
	}
}

// eventuallyLong is eventually with room for tunnels to settle on a busy -race runner.
// (Tests here set the package-level testSetup, so none of them may run in parallel.)
func eventuallyLong(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTwoDaemonLLMAPIRemoteStreamAndSecurity(t *testing.T) {
	const chunks = 4
	firstRead := make(chan struct{}, 1) // the client has read chunk 0
	upstream := make(chan []byte, 8)    // chat bodies the mock LLM received
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		select {
		case upstream <- body:
		default:
		}
		var req struct{ Stream bool }
		if json.Unmarshal(body, &req) != nil || !req.Stream { // answered at once so a regression fails fast
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"model":"remote-qwen","choices":[]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range chunks {
			if i == 1 { // the rest only once the client has the first: proves no buffering
				select {
				case <-firstRead:
				case <-r.Context().Done():
					return
				case <-time.After(15 * time.Second):
					t.Error("the client never read the first chunk before the stream ended")
					return
				}
			}
			if i > 0 {
				time.Sleep(40 * time.Millisecond)
			}
			fmt.Fprintf(w, "data: {\"model\":\"remote-qwen\",\"n\":%d}\n\n", i)
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(llm.Close)
	testSetup = llmTypes(llm.URL + "/v1")
	defer func() { testSetup = nil }()

	port := freePort(t)
	ma, mb := mach("nA", "alpha", "127.0.0.2"), mach("nB", "beta", "127.0.0.3")
	fa, fb := &tailnettest.Fake{Users: users(7)}, &tailnettest.Fake{Users: users(7)}
	fa.Set(tailnet.Status{Self: ma, Peers: []tailnet.Machine{mb}}, nil)
	fb.Set(tailnet.Status{Self: mb, Peers: []tailnet.Machine{ma}}, nil)
	a, b := start(t, fa, port, ""), start(t, fb, port, "")
	eventually(t, "A sees B", func() bool { return stateOf(a.machines(), "nB") == "online" })
	ch := a.events()
	waitEvent(t, ch, "B snapshot", func(e event.Event) bool { return e.Type == "snapshot" && e.Machine == "nB" })
	waitEvent(t, ch, "metrics from B", func(e event.Event) bool { return e.Type == "metrics" && e.Machine == "nB" })

	status, raw := a.do("POST", "/api/v1/local/nodes", `{"type":"test.llm","title":"GPU"}`)
	engine := createdID(t, status, raw)
	wire := fmt.Sprintf(`{"host":[{"machine":"nB","node":"computer","port":"host"}],"llm":[{"machine":"nA","node":%q,"port":"llm"}]}`, engine)

	// A remote peer may not create an exposed llm-api on B.
	for _, fields := range []string{`{"enabled":true}`, `{"access":"lan"}`} {
		if status, raw := a.do("POST", "/api/v1/m/nB/nodes", `{"type":"llm-api","title":"API","fields":`+fields+`,"inputs":`+wire+`}`); status != http.StatusForbidden || !strings.Contains(string(raw), "loopback_only") {
			t.Fatalf("remote create with %s = %d %s", fields, status, raw)
		}
	}

	apiPort := freePort(t)
	status, raw = b.do("POST", "/api/v1/local/nodes", fmt.Sprintf(`{"type":"llm-api","title":"API","fields":{"access":"local","port":%d,"enabled":true},"inputs":%s}`, apiPort, wire))
	api := createdID(t, status, raw)

	status, raw = b.do("POST", "/api/v1/local/nodes/"+api+"/call/info", "")
	var before struct{ APIKey string }
	if status != http.StatusOK || json.Unmarshal(raw, &before) != nil || before.APIKey == "" {
		t.Fatalf("local info = %d %s", status, raw)
	}

	// A remote peer sees no key and cannot rotate it.
	status, raw = a.do("POST", "/api/v1/m/nB/nodes/"+api+"/call/info", "")
	var remoteInfo struct {
		APIKey           *string `json:"apiKey"`
		APIKeyRestricted bool    `json:"apiKeyRestricted"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &remoteInfo) != nil || remoteInfo.APIKey != nil || !remoteInfo.APIKeyRestricted {
		t.Fatalf("remote info = %d %s", status, raw)
	}
	if status, raw := a.do("POST", "/api/v1/m/nB/nodes/"+api+"/call/regenerate", ""); status != http.StatusUnprocessableEntity {
		t.Fatalf("remote regenerate = %d %s", status, raw)
	}

	var info struct {
		Running    bool   `json:"running"`
		PrimaryURL string `json:"primaryUrl"`
		APIKey     string `json:"apiKey"`
		Models     []struct {
			ID     string `json:"id"`
			Online bool   `json:"online"`
		} `json:"models"`
	}
	eventuallyLong(t, "B's llm-api serves A's LLM", func() bool {
		status, raw := b.do("POST", "/api/v1/local/nodes/"+api+"/call/info", "")
		return status == http.StatusOK && json.Unmarshal(raw, &info) == nil && info.Running && len(info.Models) == 1 && info.Models[0].Online
	})
	if info.APIKey != before.APIKey || info.PrimaryURL != fmt.Sprintf("http://127.0.0.1:%d/v1", apiPort) {
		t.Fatalf("local info = %+v", info)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	send := func(method, path, body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, info.PrimaryURL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+info.APIKey)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := send("GET", "/models", "")
	models, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(models), `"remote-qwen"`) {
		t.Fatalf("models = %d %s", res.StatusCode, models)
	}

	res = send("POST", "/chat/completions", `{"model":"default","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		t.Fatalf("chat = %d %s", res.StatusCode, body)
	}
	var sent struct{ Model string }
	if err := json.Unmarshal(<-upstream, &sent); err != nil || sent.Model != "remote-qwen" {
		t.Fatalf("upstream model = %q %v", sent.Model, err)
	}
	scanner := bufio.NewScanner(res.Body)
	var got []string
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		got = append(got, line)
		if len(got) == 1 {
			firstRead <- struct{}{}
		}
	}
	res.Body.Close()
	if scanner.Err() != nil || len(got) != chunks+1 || got[chunks] != "data: [DONE]" || !strings.Contains(got[0], `"model":"remote-qwen"`) {
		t.Fatalf("stream = %q %v", got, scanner.Err())
	}

	// A remote peer may unwire the LLM; the endpoint then has no default model.
	if status, raw := a.do("PATCH", "/api/v1/m/nB/nodes/"+api, `{"inputs":{"llm":[]}}`); status != http.StatusOK {
		t.Fatalf("remote unwire = %d %s", status, raw)
	}
	eventuallyLong(t, "chat refused once unwired", func() bool {
		res := send("POST", "/chat/completions", `{"model":"default","messages":[{"role":"user","content":"hi"}]}`)
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode == http.StatusServiceUnavailable
	})
}

// flappySource answers Tailscale polls from a script: an address, or failures.
type flappySource struct {
	mu       sync.Mutex
	ip       string
	failNext int  // fail this many polls, then answer
	down     bool // fail every poll
	polls    int
	probe    func() string // what llm-api sees, recorded before each poll
	seen     []string      // seen[i]: probe() just before poll i+1, so after poll i was handled
}

func (f *flappySource) Status(context.Context) (tailnet.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.probe != nil {
		f.seen = append(f.seen, f.probe())
	}
	if f.down || f.failNext > 0 {
		f.failNext--
		return tailnet.Status{}, errors.New("tailscale: down")
	}
	return tailnet.Status{Self: mach("nA", "alpha", f.ip)}, nil
}

func (f *flappySource) WhoIs(context.Context, string) (int64, error) { return 7, nil }

func (f *flappySource) set(edit func(*flappySource)) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(f)
	return f.polls
}

func TestWatchDebouncesNetworkChanges(t *testing.T) {
	src := &flappySource{ip: "127.0.0.2"}
	d := &daemon{o: Options{DataDir: t.TempDir(), Port: freePort(t), Retry: fast}, source: newLatest(src)}
	st, _ := d.source.refresh(context.Background())
	d.adopt(st.Self)
	d.llmIP = d.ip                  // as Run does before creating the llm-api manager
	src.set(func(f *flappySource) { // from here on polls counts watch's polls only, so seen[i] pairs with poll i+1
		f.polls, f.probe = 0, func() string { return d.llmTailnetIP() + "|" + d.selfDNS() }
	})
	var notified atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.watch(ctx, http.NotFoundHandler(), func() { notified.Add(1) }) }()
	t.Cleanup(func() {
		cancel()
		<-done
		d.mu.Lock()
		if d.tailnet != nil {
			_ = d.tailnet.Close()
		}
		d.mu.Unlock()
	})
	after := func(polls int) { // waits until watch has polled polls more times
		t.Helper()
		target := src.set(func(*flappySource) {}) + polls
		eventuallyLong(t, "polls", func() bool { return src.set(func(*flappySource) {}) >= target })
	}
	expect := func(want int32) {
		t.Helper()
		if got := notified.Load(); got != want {
			t.Fatalf("notified %d times, want %d", got, want)
		}
	}

	after(3)
	expect(0) // the address did not move
	src.set(func(f *flappySource) { f.ip = "127.0.0.3" })
	eventuallyLong(t, "new address", func() bool { return notified.Load() == 1 })
	const old = "127.0.0.3|alpha.example.ts.net"
	seenAfter := func(p0, failures int) string { // what llm-api saw once failures polls since p0 had failed
		t.Helper()
		var v string
		src.set(func(f *flappySource) { v = f.seen[p0+failures] })
		return v
	}
	p0 := src.set(func(f *flappySource) { f.failNext = tailnetFailLimit - 1 })
	after(tailnetFailLimit + 2)
	expect(2) // a short flap back to the same address notifies once, so a dead listener rebinds
	after(3)
	expect(2) // and only once
	for i := 1; i < tailnetFailLimit; i++ {
		if got := seenAfter(p0, i); got != old {
			t.Fatalf("during a blip, after %d failed polls llm-api saw %q, want %q", i, got, old)
		}
	}
	p0 = src.set(func(f *flappySource) { f.down = true })
	eventuallyLong(t, "Tailscale down", func() bool { return notified.Load() == 3 })
	after(5)
	expect(3) // once, not on every failed poll
	for i := 1; i < tailnetFailLimit; i++ {
		if got := seenAfter(p0, i); got != old {
			t.Fatalf("after %d failed polls llm-api saw %q, want %q", i, got, old)
		}
	}
	if got := seenAfter(p0, tailnetFailLimit); got != "|" {
		t.Fatalf("after %d failed polls llm-api saw %q, want no address", tailnetFailLimit, got)
	}
	src.set(func(f *flappySource) { f.down = false })
	eventuallyLong(t, "Tailscale back", func() bool { return notified.Load() == 4 })
	if got := d.llmTailnetIP() + "|" + d.selfDNS(); got != old {
		t.Fatalf("after recovery llm-api sees %q, want %q", got, old)
	}
}

// A Tailscale poll that fails for less than tailnetFailLimit polls in a row must not
// drop the tailnet listener or the address its auth checks, so phones and peers stay connected.
func TestWatchKeepsTailnetListenerDuringBlip(t *testing.T) {
	src := &flappySource{ip: "127.0.0.2"}
	d := &daemon{o: Options{DataDir: t.TempDir(), Port: freePort(t), Retry: fast}, source: newLatest(src)}
	st, _ := d.source.refresh(context.Background())
	d.adopt(st.Self)
	d.llmIP = d.ip
	d.bind(http.NotFoundHandler())
	d.mu.Lock()
	first := d.tailnet
	d.mu.Unlock()
	if first == nil {
		t.Fatal("no tailnet listener after bind")
	}
	src.set(func(f *flappySource) {
		f.polls, f.probe = 0, func() string {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.tailnet != first {
				return "replaced"
			}
			return d.ip
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.watch(ctx, http.NotFoundHandler(), func() {}) }()
	t.Cleanup(func() {
		cancel()
		<-done
		d.mu.Lock()
		if d.tailnet != nil {
			_ = d.tailnet.Close()
		}
		d.mu.Unlock()
	})
	polls := func() int { return src.set(func(*flappySource) {}) }

	src.set(func(f *flappySource) { f.failNext = tailnetFailLimit - 1 })
	eventuallyLong(t, "blip and recovery", func() bool { return polls() >= tailnetFailLimit+2 })
	var seen []string
	src.set(func(f *flappySource) { seen = append(seen, f.seen...) })
	for i, got := range seen[1:] {
		if got != "127.0.0.2" {
			t.Fatalf("after poll %d (fewer than %d failures in a row) the listener state was %q, want the original listener on 127.0.0.2", i+1, tailnetFailLimit, got)
		}
	}

	p0 := src.set(func(f *flappySource) { f.down = true })
	eventuallyLong(t, "Tailscale down", func() bool { return polls() >= p0+tailnetFailLimit+1 })
	d.mu.Lock()
	gone := d.tailnet == nil && d.ip == ""
	d.mu.Unlock()
	if !gone {
		t.Fatalf("after %d failed polls the tailnet listener is still up", tailnetFailLimit)
	}
	src.set(func(f *flappySource) { f.down = false })
	eventuallyLong(t, "listener rebuilt after recovery", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.tailnet != nil && d.ip == "127.0.0.2"
	})
}
