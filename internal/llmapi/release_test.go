package llmapi

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// loadGemma starts node n1 wired to f (the user loaded qwen3-8b by hand) and has it load gemma-3-12b.
func loadGemma(t *testing.T, m *Manager, f *fakeLMStudio) {
	t.Helper()
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	chatOK(t, base, key, f, "gemma-3-12b")
	if got := f.took(); !slices.Equal(got, []string{"load gemma-3-12b 0"}) {
		t.Fatalf("load: %v", got)
	}
}

func TestReleaseEngineUnloadsOnlyWhatItLoaded(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded, "qwen3-8b")
	loadGemma(t, m, f)

	m.ReleaseEngine(refA.Node)
	if got := f.took(); !slices.Equal(got, []string{"unload gemma-3-12b"}) {
		t.Fatalf("release: %v", got)
	}
	if !f.isLoaded("qwen3-8b") || m.loaded.get("m1/"+refA.Node) != "" {
		t.Fatalf("user model loaded %v, record %q", f.isLoaded("qwen3-8b"), m.loaded.get("m1/"+refA.Node))
	}
	m.ReleaseEngine(refA.Node) // nothing of ours is left
	if got := f.took(); len(got) != 0 {
		t.Fatalf("second release: %v", got)
	}
}

func TestReleaseEngineAfterTheWireIsGone(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	loadGemma(t, m, f)
	startNode(t, m, "n1", nil) // a deleted engine node drops its wire before it stops
	m.ReleaseEngine(refA.Node)
	if got := f.took(); !slices.Equal(got, []string{"unload gemma-3-12b"}) {
		t.Fatalf("release: %v", got)
	}
}

func TestReleaseEngineForgetsAModelUnloadedByHand(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	loadGemma(t, m, f)
	f.mu.Lock()
	delete(f.loaded, "gemma-3-12b")
	f.mu.Unlock()
	m.ReleaseEngine(refA.Node)
	if got := f.took(); len(got) != 0 || m.loaded.get("m1/"+refA.Node) != "" {
		t.Fatalf("actions %v, record %q", got, m.loaded.get("m1/"+refA.Node))
	}
}

func TestReleaseEngineToleratesAStoppedLMStudio(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	loadGemma(t, m, f)
	f.Close()
	start := time.Now()
	m.ReleaseEngine(refA.Node)
	if d := time.Since(start); d > releaseTimeout+time.Second {
		t.Fatalf("release took %v", d)
	}
	if m.loaded.get("m1/"+refA.Node) == "" { // kept, so the next load still frees it
		t.Fatal("record dropped without an unload")
	}
	m.ReleaseEngine("unknown-node") // never loaded anything: returns at once
}

func TestModelSwitchUnloadsTheOldModelItLoaded(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	base, key := startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	if res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default")); res.StatusCode != http.StatusOK {
		t.Fatalf("default: %d %s", res.StatusCode, body)
	}
	next(t, f.got)
	if got := f.took(); !slices.Equal(got, []string{"load qwen3-8b 0"}) {
		t.Fatalf("load: %v", got)
	}
	// Editing the engine's Model restarts it: its offer is empty (Starting) before the new one.
	startNode(t, m, "n1", nil, resolve.Input{Ref: refA})
	startNode(t, m, "n1", nil, withRoot(refA, f.URL, "gemma-3-12b", nil))
	waitActions(t, f, []string{"unload qwen3-8b"})

	// A switch away from a model AgentTree did not load leaves its own model alone.
	chatOK(t, base, key, f, "phi-4")
	f.took()
	startNode(t, m, "n1", nil, withRoot(refA, f.URL, "qwen3-8b", nil))
	time.Sleep(300 * time.Millisecond) // the background check has nothing to unload

	if got := f.took(); len(got) != 0 || !f.isLoaded("phi-4") {
		t.Fatalf("switch from a model not ours: %v", got)
	}
}

func waitActions(t *testing.T, f *fakeLMStudio, want []string) {
	t.Helper()
	var got []string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got = append(got, f.took()...)
		if slices.Equal(got, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("actions %v, want %v", got, want)
}

func TestReleaseEngineAfterARestartWithTheEngineOffline(t *testing.T) {
	m := newTestManager(t, "", "")
	f := newFakeLMStudio(t, true, downloaded)
	loadGemma(t, m, f)
	dir := m.keys.path[:len(m.keys.path)-len(keyFile)]
	m.Shutdown()

	m2, err := New(context.Background(), dir, testReserved, func() string { return "" }, func() string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	m2.allowEphemeralPort, m2.self = true, "m1"
	t.Cleanup(m2.Shutdown)
	startNode(t, m2, "n1", nil, resolve.Input{Ref: refA}) // turning the engine off empties its offer first
	m2.ReleaseEngine(refA.Node)
	if got := f.took(); !slices.Equal(got, []string{"unload gemma-3-12b"}) {
		t.Fatalf("release after restart: %v", got)
	}
	if m2.loaded.get("m1/"+refA.Node) != "" || m2.loadedAt.get("m1/"+refA.Node) != "" {
		t.Fatal("records kept after the unload")
	}
}
