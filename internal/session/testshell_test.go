package session

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func TestShellRegistrationAndLifecycle(t *testing.T) {
	ctx := context.Background()
	m := New(ctx)
	defer m.Shutdown()
	reg := resolve.NewRegistry()
	if err := resolve.RegisterBuiltins(reg, "nA"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Type("test.shell"); ok {
		t.Fatal("test shell shipped by default")
	}
	if err := RegisterTestShell(reg, m, "nA"); err != nil {
		t.Fatal(err)
	}
	rt := &shellRuntime{m, "nA"}
	request := resolve.Request{Node: graph.Node{ID: "abc", Fields: map[string]any{"running": true}}}
	result, err := rt.Resolve(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	var offer map[string]string
	if json.Unmarshal(result.Outputs["session"], &offer) != nil || offer["machine"] != "nA" || offer["sessionId"] != "abc" {
		t.Fatalf("offer: %s", result.Outputs["session"])
	}
	first, _ := m.Info("abc")
	if _, err = rt.Resolve(ctx, request); err != nil {
		t.Fatal(err)
	}
	second, _ := m.Info("abc")
	if first.StartedAt != second.StartedAt {
		t.Fatal("duplicate shell")
	}
	request.Node.Fields["running"] = false
	if _, err = rt.Resolve(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Info("abc"); ok {
		t.Fatal("shell still open")
	}
	request.Node.Fields["running"] = true
	if _, err = rt.Resolve(ctx, request); err != nil {
		t.Fatal(err)
	}
	rt.Remove("abc")
	if _, ok := m.Info("abc"); ok {
		t.Fatal("removed shell still open")
	}
}
