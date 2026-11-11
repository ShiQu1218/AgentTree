package resolve

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func TestPublishHookCoversResolveEmitAndDeletion(t *testing.T) {
	reg := NewRegistry()
	must(t, RegisterBuiltins(reg, self))
	must(t, reg.Register(graph.Type{Name: "test.source", Title: "Source", Outputs: []graph.Port{{Name: "llm", Type: "llm"}}}, RuntimeFunc(func(context.Context, Request) (Result, error) {
		return Result{Outputs: map[string]json.RawMessage{"llm": json.RawMessage(`"private"`), "undeclared": json.RawMessage(`"private"`)}}, nil
	})))
	st, err := store.Open(t.TempDir(), self, "Computer", reg)
	must(t, err)
	n, err := st.Create(graph.Node{Type: "test.source", Title: "Source"})
	must(t, err)
	deleted := make(chan struct{}, 1)
	e := New(Options{Self: self, Store: st, Registry: reg, Publish: func(id string, outputs map[string]Output) map[string]Output {
		if id != n.ID {
			return outputs
		}
		if outputs == nil {
			deleted <- struct{}{}
			return nil
		}
		if _, ok := outputs["undeclared"]; ok {
			t.Error("hook received undeclared output")
		}
		out := outputs["llm"]
		if out.Type != "llm" {
			t.Errorf("output type: %q", out.Type)
		}
		out.Value = json.RawMessage(`"published"`)
		return map[string]Output{"llm": out}
	}})
	_, updates, stop := e.Subscribe()
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	defer func() { cancel(); <-done }()
	wait := func(want string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case u := <-updates:
				if u.ID != n.ID || u.State.Status.Message != want {
					continue
				}
				if string(u.State.Outputs["llm"].Value) != `"published"` {
					t.Fatalf("unprocessed update: %+v", u)
				}
				states, _, closeSub := e.Subscribe()
				closeSub()
				if string(states[n.ID].Outputs["llm"].Value) != `"published"` {
					t.Fatal("unprocessed snapshot")
				}
				return
			case <-deadline:
				t.Fatal("missing published update")
			}
		}
	}
	wait("")
	e.Emit(n.ID, Result{Outputs: map[string]json.RawMessage{"llm": json.RawMessage(`"private emit"`)}, Status: Status{Message: "emitted"}})
	wait("emitted")
	must(t, st.Delete(n.ID))
	select {
	case <-deleted:
	case <-time.After(2 * time.Second):
		t.Fatal("deletion did not revoke outputs")
	}
}
