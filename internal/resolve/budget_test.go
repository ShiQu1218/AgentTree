package resolve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func bigOffer(bytes int) json.RawMessage {
	raw, _ := json.Marshal(strings.Repeat("x", bytes))
	return raw
}

func (w *world) statesSize() int {
	states, _, cancel := w.engine.Subscribe()
	cancel()
	raw, err := json.Marshal(states)
	must(w.t, err)
	return len(raw)
}

// Plugin outputs reach a peer inside the snapshot event, so all of them
// together must stay under the state budget whatever the plugins publish.
func TestStatesStayUnderTheirBudget(t *testing.T) {
	w := newWorld(t)
	a := w.create("engine", map[string]any{"model": "m"})
	b := w.create("engine", map[string]any{"model": "m"})
	w.waitStatus(a.ID, StateOK)
	w.waitStatus(b.ID, StateOK)

	w.engine.Emit(a.ID, Result{Outputs: map[string]json.RawMessage{"llm": bigOffer(MaxStatesBytes * 3 / 4)}})
	eventually(t, "a publishes its large offer", func() bool {
		st, _ := w.state(a.ID)
		return len(st.Outputs["llm"].Value) > MaxStatesBytes/2
	})

	w.engine.Emit(b.ID, Result{Outputs: map[string]json.RawMessage{"llm": bigOffer(MaxStatesBytes / 2)}})
	st := w.waitStatus(b.ID, StateError)
	if len(st.Outputs) != 0 || !strings.Contains(st.Status.Message, "too large") {
		t.Fatalf("over-budget state was not replaced: %d outputs, %q", len(st.Outputs), st.Status.Message)
	}
	if got := w.statesSize(); got > MaxStatesBytes {
		t.Fatalf("states encode to %d bytes, budget %d", got, MaxStatesBytes)
	}
	if st, _ := w.state(a.ID); len(st.Outputs["llm"].Value) < MaxStatesBytes/2 {
		t.Fatal("the state already within the budget was dropped")
	}

	// Freeing room lets the other node publish.
	w.engine.Emit(a.ID, Result{Outputs: map[string]json.RawMessage{"llm": json.RawMessage(`"small"`)}})
	eventually(t, "a shrinks", func() bool {
		st, _ := w.state(a.ID)
		return string(st.Outputs["llm"].Value) == `"small"`
	})
	// b is resolved again on its own once there is room.
	st = w.waitStatus(b.ID, StateOK)
	if string(st.Outputs["llm"].Value) != `{"model":"m"}` {
		t.Fatalf("b after retry: %s", st.Outputs["llm"].Value)
	}
	w.engine.Emit(b.ID, Result{Outputs: map[string]json.RawMessage{"llm": bigOffer(MaxStatesBytes / 2)}})
	eventually(t, "b publishes its large offer", func() bool {
		st, _ := w.state(b.ID)
		return len(st.Outputs["llm"].Value) > MaxStatesBytes/4
	})

	// A deleted node returns its share.
	must(t, w.store.Delete(b.ID))
	eventually(t, "b's share is returned", func() bool { return w.statesSize() < MaxStatesBytes/4 })
	w.engine.Emit(a.ID, Result{Outputs: map[string]json.RawMessage{"llm": bigOffer(MaxStatesBytes * 3 / 4)}})
	eventually(t, "a publishes again", func() bool {
		st, _ := w.state(a.ID)
		return st.Status.State == StateOK && len(st.Outputs["llm"].Value) > MaxStatesBytes/2
	})
}

// Node types also travel in the snapshot, so plugins cannot register more than its share.
func TestTypesStayUnderTheirBudget(t *testing.T) {
	reg := NewRegistry()
	must(t, RegisterBuiltins(reg, self))
	big := func(name string) graph.Type {
		fields := make([]graph.Field, 0, 16)
		for i := range 16 {
			fields = append(fields, graph.Field{Name: fmt.Sprintf("f%d", i), Widget: graph.WidgetText, Default: strings.Repeat("x", 4000)})
		}
		return graph.Type{Name: name, Title: "Big", Plugin: "big", Fields: fields}
	}
	var err error
	for i := 0; err == nil && i < 1000; i++ {
		err = reg.Register(big(fmt.Sprintf("big.t%d", i)), RuntimeFunc(nil))
	}
	if !errors.Is(err, ErrTypesLimit) {
		t.Fatalf("register past the budget: %v", err)
	}
	raw, _ := json.Marshal(reg.List())
	if len(raw) > MaxTypesBytes {
		t.Fatalf("types encode to %d bytes, budget %d", len(raw), MaxTypesBytes)
	}
	// Replacing a type with a smaller one still works at the limit.
	must(t, reg.Register(graph.Type{Name: "big.t0", Title: "Small", Plugin: "big"}, RuntimeFunc(nil)))
}

// The three budgets, plus what the server adds per node and the event
// envelope, must fit in one event, or a full machine shows offline on its peers.
func TestSnapshotBudgetsFitInOneEvent(t *testing.T) {
	const id = "0123456789abcdef"
	perNode := stateSize(id, tooLarge()) + // over-budget states are replaced, never dropped
		len(`,"secretSet":[]`) // added by the server to each public node
	envelope := 64 << 10
	total := store.MaxNodesBytes + MaxStatesBytes + MaxTypesBytes + store.MaxNodes*perNode + envelope
	if total > event.MaxBytes {
		t.Fatalf("worst-case snapshot is %d bytes, event limit %d", total, event.MaxBytes)
	}
}

// A replaced state publishes no outputs, so what Publish set up for them is released.
func TestReplacedStateReleasesPublishedOutputs(t *testing.T) {
	reg := NewRegistry()
	must(t, RegisterBuiltins(reg, self))
	must(t, reg.Register(graph.Type{Name: "test.big", Title: "Big", Outputs: []graph.Port{{Name: "llm", Type: "llm"}}}, RuntimeFunc(func(context.Context, Request) (Result, error) {
		return Result{Outputs: map[string]json.RawMessage{"llm": bigOffer(MaxStatesBytes)}}, nil
	})))
	st, err := store.Open(t.TempDir(), self, "Computer", reg)
	must(t, err)
	n, err := st.Create(graph.Node{Type: "test.big", Title: "Big"})
	must(t, err)
	var mu sync.Mutex
	var last map[string]Output
	calls := 0
	e := New(Options{Self: self, Store: st, Registry: reg, Publish: func(id string, outputs map[string]Output) map[string]Output {
		if id == n.ID {
			mu.Lock()
			last, calls = outputs, calls+1
			mu.Unlock()
		}
		return outputs
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(t, "the big state is replaced and released", func() bool {
		mu.Lock()
		defer mu.Unlock()
		states, _, stop := e.Subscribe()
		stop()
		return states[n.ID].Status.State == StateError && calls >= 2 && last == nil
	})
}
