package llmapi

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type reply struct {
	status int
	body   string
	err    error
}

// postAsync sends a chat body from its own goroutine.
func postAsync(base, key, body string) chan reply {
	ch := make(chan reply, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(body))
		if err != nil {
			ch <- reply{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			ch <- reply{err: err}
			return
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		ch <- reply{res.StatusCode, string(out), err}
	}()
	return ch
}

func await(t *testing.T, ch chan reply) reply {
	t.Helper()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no reply")
	}
	return reply{}
}

// startStream loads model, then starts a stream on it that the fake holds open.
func startStream(t *testing.T, base, key string, f *fakeLMStudio, model string) chan reply {
	t.Helper()
	chatOK(t, base, key, f, model)
	f.took()
	f.mu.Lock()
	gate := make(chan struct{})
	f.gate = gate
	f.mu.Unlock()
	t.Cleanup(func() { release(gate) }) // a failed test must not leave the fake server blocked
	stream := postAsync(base, key, `{"model":"`+model+`","stream":true,"messages":[]}`)
	if s := next(t, f.got); upstreamModel(t, s) != model {
		t.Fatalf("stream went to %q", upstreamModel(t, s))
	}
	return stream
}

func release(gate chan struct{}) {
	select {
	case <-gate:
	default:
		close(gate)
	}
}

func streamDone(t *testing.T, stream chan reply) {
	t.Helper()
	if r := await(t, stream); r.status != http.StatusOK || !strings.HasSuffix(r.body, "data: [DONE]\n\n") {
		t.Fatalf("stream: %d %q", r.status, r.body)
	}
}

func TestSwitchWaitsForAStreamOnTheModelItUnloads(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	stream := startStream(t, base, key, f, "gemma-3-12b")

	other := postAsync(base, key, `{"model":"phi-4","messages":[]}`)
	time.Sleep(200 * time.Millisecond)
	if got := f.took(); len(got) != 0 {
		t.Fatalf("acted while a stream used the model: %v", got)
	}
	release(f.gate)
	streamDone(t, stream)
	if r := await(t, other); r.status != http.StatusOK {
		t.Fatalf("other model: %d %s", r.status, r.body)
	}
	if got := f.took(); !slices.Equal(got, []string{"stream end gemma-3-12b", "unload gemma-3-12b", "load phi-4 0"}) {
		t.Fatalf("actions: %v", got)
	}
}

func TestSwitchGivesUpWhileTheModelStaysBusy(t *testing.T) {
	old := busyTimeout
	busyTimeout = 100 * time.Millisecond
	t.Cleanup(func() { busyTimeout = old })
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	stream := startStream(t, base, key, f, "gemma-3-12b")

	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("phi-4"))
	openAIError(t, res, body, http.StatusServiceUnavailable)
	if !strings.Contains(string(body), `"code":"model_busy"`) {
		t.Fatalf("body = %s", body)
	}
	release(f.gate)
	streamDone(t, stream)
	if got := f.took(); !slices.Equal(got, []string{"stream end gemma-3-12b"}) {
		t.Fatalf("actions: %v", got)
	}
}

func TestWaitingSwitchLetsTheLoadedModelServe(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	stream := startStream(t, base, key, f, "gemma-3-12b")
	other := postAsync(base, key, `{"model":"phi-4","messages":[]}`)
	time.Sleep(100 * time.Millisecond)

	m.mu.Lock()
	for _, wb := range m.instances["n1"].wires {
		wb.catalogAt = time.Time{} // stale: the request takes the engine lock
	}
	m.mu.Unlock()
	chatOK(t, base, key, f, "gemma-3-12b")
	if got := f.took(); len(got) != 0 {
		t.Fatalf("acted while a stream used the model: %v", got)
	}
	release(f.gate)
	streamDone(t, stream)
	if r := await(t, other); r.status != http.StatusOK {
		t.Fatalf("other model: %d %s", r.status, r.body)
	}
	if got := f.took(); !slices.Equal(got, []string{"stream end gemma-3-12b", "unload gemma-3-12b", "load phi-4 0"}) {
		t.Fatalf("actions: %v", got)
	}
}

// holdOwnModel has node n1 load its engine's own model qwen3-8b and keeps a stream on it open.
func holdOwnModel(t *testing.T, m *Manager, f *fakeLMStudio) chan reply {
	t.Helper()
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	return startStream(t, base, key, f, "qwen3-8b")
}

// switchSettled waits until no switch unload runs on refA's engine.
func switchSettled(t *testing.T, m *Manager) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		busy := m.switching["m1/"+refA.Node]
		m.mu.Unlock()
		if !busy {
			return
		}
	}
	t.Fatal("the switch unload never ended")
}

func shorten(t *testing.T, v *time.Duration, d time.Duration) {
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}

func TestModelSwitchWaitsForAStreamOnTheOldModel(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	stream := holdOwnModel(t, m, f)

	// A switch that keeps the engine online: the stream on the old model goes on.
	startNode(t, m, "n1", nil, withRoot(refA, f.URL, "gemma-3-12b", nil))
	time.Sleep(200 * time.Millisecond)
	if got := f.took(); len(got) != 0 {
		t.Fatalf("acted while a stream used the old model: %v", got)
	}
	release(f.gate)
	streamDone(t, stream)
	waitActions(t, f, []string{"stream end qwen3-8b", "unload qwen3-8b"})
}

func TestModelSwitchKeepsABusyModelPastBusyTimeout(t *testing.T) {
	shorten(t, &busyTimeout, 100*time.Millisecond)
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	stream := holdOwnModel(t, m, f)

	startNode(t, m, "n1", nil, withRoot(refA, f.URL, "gemma-3-12b", nil))
	switchSettled(t, m) // past busyTimeout: the switch gave up
	release(f.gate)
	streamDone(t, stream)
	if got := f.took(); !slices.Equal(got, []string{"stream end qwen3-8b"}) || !f.isLoaded("qwen3-8b") {
		t.Fatalf("actions %v, loaded %v", got, f.isLoaded("qwen3-8b"))
	}
	if m.loaded.get("m1/"+refA.Node) != "qwen3-8b" {
		t.Fatal("the record of the model it loaded is gone")
	}
}

func TestReleaseEngineWaitsForAStream(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	stream := holdOwnModel(t, m, f)

	released := make(chan struct{})
	go func() { m.ReleaseEngine(refA.Node); close(released) }()
	time.Sleep(200 * time.Millisecond)
	if got := f.took(); len(got) != 0 {
		t.Fatalf("acted while a stream used the model: %v", got)
	}
	release(f.gate)
	streamDone(t, stream)
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("ReleaseEngine did not return")
	}
	if got := f.took(); !slices.Equal(got, []string{"stream end qwen3-8b", "unload qwen3-8b"}) {
		t.Fatalf("actions: %v", got)
	}
}

func TestReleaseEngineUnloadsAfterItsGrace(t *testing.T) {
	shorten(t, &releaseGrace, 100*time.Millisecond)
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	stream := holdOwnModel(t, m, f)

	start := time.Now()
	m.ReleaseEngine(refA.Node) // the engine stops next and cuts the stream anyway
	if d := time.Since(start); d < releaseGrace {
		t.Fatalf("released after %v, before the grace of %v", d, releaseGrace)
	}
	if got := f.took(); !slices.Equal(got, []string{"unload qwen3-8b"}) {
		t.Fatalf("actions: %v", got)
	}
	release(f.gate)
	await(t, stream)
}

func TestModelSwitchBackKeepsTheModel(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	stream := holdOwnModel(t, m, f)

	startNode(t, m, "n1", nil, withRoot(refA, f.URL, "gemma-3-12b", nil)) // waits for the stream
	startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))    // and back again
	release(f.gate)
	streamDone(t, stream)
	switchSettled(t, m)
	if got := f.took(); !slices.Equal(got, []string{"stream end qwen3-8b"}) || !f.isLoaded("qwen3-8b") {
		t.Fatalf("actions %v, loaded %v", got, f.isLoaded("qwen3-8b"))
	}
}
