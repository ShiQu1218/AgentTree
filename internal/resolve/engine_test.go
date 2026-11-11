package resolve

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

const self = "nSELF"

// engineRuntime offers its model field on the llm port.
type engineRuntime struct {
	mu      sync.Mutex
	calls   int
	removed []string
}

func (r *engineRuntime) Resolve(_ context.Context, req Request) (Result, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	model, _ := req.Node.Fields["model"].(string)
	switch model {
	case "":
		return Result{Status: Status{State: StateStarting}}, nil
	case "broken":
		return Result{}, errors.New("the model file is damaged")
	case "panic":
		panic("boom")
	}
	offer, _ := json.Marshal(map[string]string{"model": model})
	return Result{Outputs: map[string]json.RawMessage{"llm": offer, "undeclared": offer}}, nil
}

func (r *engineRuntime) Call(_ context.Context, _ graph.Node, name string, _ json.RawMessage) (json.RawMessage, error) {
	if name != "models" {
		return nil, ErrNoCall
	}
	return json.RawMessage(`["m1","m2"]`), nil
}

func (r *engineRuntime) Remove(id string) {
	r.mu.Lock()
	r.removed = append(r.removed, id)
	r.mu.Unlock()
}

func (r *engineRuntime) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// agentRuntime reports the models it was offered.
type agentRuntime struct {
	mu   sync.Mutex
	seen []string
}

func (r *agentRuntime) Resolve(_ context.Context, req Request) (Result, error) {
	models := []string{}
	for _, in := range req.Inputs["llm"] {
		var offer struct{ Model string }
		if in.Offer != nil {
			_ = json.Unmarshal(in.Offer, &offer)
			models = append(models, offer.Model)
		}
	}
	r.mu.Lock()
	r.seen = models
	r.mu.Unlock()
	return Result{}, nil
}

func (r *agentRuntime) models() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

type fakePeers struct {
	mu   sync.Mutex
	ch   chan event.Event
	subs int
}

func (p *fakePeers) Subscribe() (<-chan event.Event, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subs++
	p.ch = make(chan event.Event, 16)
	return p.ch, func() {}
}

func (p *fakePeers) send(t *testing.T, typ, machine string, data any) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		p.mu.Lock()
		ch := p.ch
		p.mu.Unlock()
		if ch != nil {
			e := event.New(typ, data)
			e.Machine = machine
			ch <- e
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the engine never subscribed to its peers")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type world struct {
	t      *testing.T
	store  *store.Store
	reg    *Registry
	engine *Engine
	eng    *engineRuntime
	agent  *agentRuntime
	peers  *fakePeers
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, reg: NewRegistry(), eng: &engineRuntime{}, agent: &agentRuntime{}, peers: &fakePeers{}}
	if err := RegisterBuiltins(w.reg, self); err != nil {
		t.Fatal(err)
	}
	w.register("engine", w.eng)
	must(t, w.reg.Register(graph.Type{Name: "agent", Title: "Agent",
		Inputs: []graph.Port{{Name: "host", Type: "host"}, {Name: "llm", Type: "llm", Many: true}}}, w.agent))
	st, err := store.Open(t.TempDir(), self, "alpha", w.reg)
	must(t, err)
	w.store = st
	w.engine = New(Options{Self: self, Store: st, Registry: w.reg, Peers: w.peers, Log: t.Logf})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.engine.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return w
}

func (w *world) register(name string, rt Runtime) {
	must(w.t, w.reg.Register(graph.Type{Name: name, Title: "Engine",
		Inputs:  []graph.Port{{Name: "host", Type: "host"}},
		Outputs: []graph.Port{{Name: "llm", Type: "llm"}},
		Fields:  []graph.Field{{Name: "model", Widget: graph.WidgetSelect}}}, rt))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) create(typ string, fields map[string]any, llm ...graph.Ref) graph.Node {
	w.t.Helper()
	inputs := map[string][]graph.Ref{"host": {{Machine: self, Node: graph.ComputerID, Port: "host"}}}
	if len(llm) > 0 {
		inputs["llm"] = llm
	}
	n, err := w.store.Create(graph.Node{Type: typ, Title: typ, Fields: fields, Inputs: inputs})
	must(w.t, err)
	return n
}

func (w *world) state(id string) (State, bool) {
	states, _, cancel := w.engine.Subscribe()
	cancel()
	st, ok := states[id]
	return st, ok
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *world) waitStatus(id, want string) State {
	w.t.Helper()
	var st State
	eventually(w.t, id+" reaches "+want, func() bool {
		st, _ = w.state(id)
		return st.Status.State == want
	})
	return st
}

func llmRef(machine, node string) graph.Ref {
	return graph.Ref{Machine: machine, Node: node, Port: "llm"}
}

func sameModels(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestOffersFlowAlongWires(t *testing.T) {
	w := newWorld(t)
	computer := w.waitStatus(graph.ComputerID, StateOK)
	if out := computer.Outputs["host"]; out.Type != "host" || string(out.Value) != `{"machine":"nSELF"}` {
		t.Fatalf("host offer = %+v", out)
	}

	engine := w.create("engine", map[string]any{"model": "m1"})
	agent := w.create("agent", nil, llmRef(self, engine.ID))
	st := w.waitStatus(engine.ID, StateOK)
	if len(st.Outputs) != 1 || st.Outputs["llm"].Type != "llm" {
		t.Fatalf("only declared ports are published, got %+v", st.Outputs)
	}
	eventually(t, "agent sees m1", func() bool { return sameModels(w.agent.models(), "m1") })

	_, err := w.store.Update(engine.ID, store.Patch{Fields: map[string]any{"model": "m2"}})
	must(t, err)
	eventually(t, "agent sees m2", func() bool { return sameModels(w.agent.models(), "m2") })

	// A runtime may publish by itself.
	w.engine.Emit(engine.ID, Result{Outputs: map[string]json.RawMessage{"llm": json.RawMessage(`{"model":"m3"}`)}})
	eventually(t, "agent sees m3", func() bool { return sameModels(w.agent.models(), "m3") })

	must(t, w.store.Delete(engine.ID))
	eventually(t, "agent loses its offer", func() bool { return len(w.agent.models()) == 0 })
	eventually(t, "engine state is dropped", func() bool { _, ok := w.state(engine.ID); return !ok })
	eventually(t, "runtime is told", func() bool {
		w.eng.mu.Lock()
		defer w.eng.mu.Unlock()
		return len(w.eng.removed) == 1 && w.eng.removed[0] == engine.ID
	})
	w.waitStatus(agent.ID, StateOK)
}

func TestStatuses(t *testing.T) {
	w := newWorld(t)
	starting := w.create("engine", nil)
	broken := w.create("engine", map[string]any{"model": "broken"})
	panics := w.create("engine", map[string]any{"model": "panic"})
	w.waitStatus(starting.ID, StateStarting)
	if st := w.waitStatus(broken.ID, StateError); st.Status.Message != "the model file is damaged" {
		t.Fatalf("message = %q", st.Status.Message)
	}
	w.waitStatus(panics.ID, StateError)

	w.reg.Unregister("engine")
	w.waitStatus(starting.ID, StatePluginMissing)
	w.register("engine", w.eng)
	w.waitStatus(starting.ID, StateStarting)
}

func TestMovingANodeDoesNotResolveIt(t *testing.T) {
	w := newWorld(t)
	engine := w.create("engine", map[string]any{"model": "m1"})
	w.waitStatus(engine.ID, StateOK)
	before := w.eng.count()
	title, pos := "renamed", graph.Position{X: 5, Y: 6}
	_, err := w.store.Update(engine.ID, store.Patch{Title: &title, Position: &pos})
	must(t, err)
	// A later field change proves the move was processed first.
	_, err = w.store.Update(engine.ID, store.Patch{Fields: map[string]any{"model": "m2"}})
	must(t, err)
	eventually(t, "field change is resolved", func() bool { return w.eng.count() > before })
	if got := w.eng.count(); got != before+1 {
		t.Fatalf("resolve ran %d times, want 1", got-before)
	}
}

func TestOffersFromAnotherMachine(t *testing.T) {
	w := newWorld(t)
	agent := w.create("agent", nil, llmRef("nB", "aaaa"))
	w.waitStatus(agent.ID, StateOfflineInput)

	offer := func(model string) map[string]any {
		return map[string]any{"outputs": map[string]any{"llm": map[string]any{"type": "llm", "value": map[string]string{"model": model}}}, "status": map[string]string{"state": "ok"}}
	}
	w.peers.send(t, "snapshot", "nB", map[string]any{"nodes": []any{}, "states": map[string]any{"aaaa": offer("remote-1")}})
	eventually(t, "agent sees the remote offer", func() bool { return sameModels(w.agent.models(), "remote-1") })
	w.waitStatus(agent.ID, StateOK)

	w.peers.send(t, "state", "nB", map[string]any{"id": "aaaa", "state": offer("remote-2")})
	eventually(t, "agent sees the new remote offer", func() bool { return sameModels(w.agent.models(), "remote-2") })

	w.peers.send(t, "machines", "", []map[string]string{{"id": "nB", "state": "offline"}})
	w.waitStatus(agent.ID, StateOfflineInput)
	eventually(t, "offer is withdrawn", func() bool { return len(w.agent.models()) == 0 })

	// A wire onto a port of another type is refused when the offer arrives.
	wrong := offer("x")
	wrong["outputs"].(map[string]any)["llm"].(map[string]any)["type"] = "session"
	w.peers.send(t, "snapshot", "nB", map[string]any{"states": map[string]any{"aaaa": wrong}})
	status := w.waitStatus(agent.ID, StateError)
	if !strings.Contains(status.Status.Message, "takes llm wires") {
		t.Fatalf("missing mismatch explanation: %+v", status.Status)
	}

	w.peers.send(t, "snapshot", "nB", map[string]any{"stale": true, "states": map[string]any{"aaaa": offer("old")}})
	w.waitStatus(agent.ID, StateOfflineInput)
}

func TestNoPeerStreamWithoutRemoteWires(t *testing.T) {
	w := newWorld(t)
	engine := w.create("engine", map[string]any{"model": "m1"})
	w.waitStatus(engine.ID, StateOK)
	w.peers.mu.Lock()
	defer w.peers.mu.Unlock()
	if w.peers.subs != 0 {
		t.Fatalf("subscribed %d times with no wire to another machine", w.peers.subs)
	}
}

func TestDeliverRewritesOffers(t *testing.T) {
	reg := NewRegistry()
	must(t, RegisterBuiltins(reg, self))
	agent := &agentRuntime{}
	engine := &engineRuntime{}
	w := &world{t: t, reg: reg, eng: engine, agent: agent}
	w.register("engine", engine)
	must(t, reg.Register(graph.Type{Name: "agent", Title: "Agent",
		Inputs: []graph.Port{{Name: "host", Type: "host"}, {Name: "llm", Type: "llm", Many: true}}}, agent))
	st, err := store.Open(t.TempDir(), self, "alpha", reg)
	must(t, err)
	w.store = st
	w.engine = New(Options{Self: self, Store: st, Registry: reg, Log: t.Logf, Deliver: func(d Delivery) json.RawMessage {
		if d.Port.Type != "llm" {
			return d.Value
		}
		return json.RawMessage(`{"model":"rewritten for ` + d.To + `"}`)
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.engine.Run(ctx)

	e := w.create("engine", map[string]any{"model": "m1"})
	a := w.create("agent", nil, llmRef(self, e.ID))
	eventually(t, "agent sees the rewritten offer", func() bool { return sameModels(agent.models(), "rewritten for "+a.ID) })
}

func TestCall(t *testing.T) {
	w := newWorld(t)
	engine := w.create("engine", nil)
	agent := w.create("agent", nil)
	got, err := w.engine.Call(context.Background(), engine.ID, "models", nil)
	if err != nil || string(got) != `["m1","m2"]` {
		t.Fatalf("got %s, err = %v", got, err)
	}
	if _, err := w.engine.Call(context.Background(), agent.ID, "models", nil); !errors.Is(err, ErrNoCall) {
		t.Fatalf("runtime without actions: err = %v", err)
	}
	if _, err := w.engine.Call(context.Background(), "missing", "models", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing node: err = %v", err)
	}
}

func TestRegistryRejectsATypeOfAnotherPlugin(t *testing.T) {
	reg := NewRegistry()
	must(t, RegisterBuiltins(reg, self))
	err := reg.Register(graph.Type{Name: "load", Title: "Fake load", Plugin: "evil"}, RuntimeFunc(func(context.Context, Request) (Result, error) { return Result{}, nil }))
	if err == nil {
		t.Fatal("a plugin replaced a built-in type")
	}
	if len(reg.List()) != len(graph.Builtins()) {
		t.Fatalf("types = %+v", reg.List())
	}
}
