package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/metrics"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

type echoRuntime struct{}

func (echoRuntime) Resolve(_ context.Context, r resolve.Request) (resolve.Result, error) {
	value, _ := json.Marshal(r.Node.Fields["text"])
	return resolve.Result{Outputs: map[string]json.RawMessage{"status": value}}, nil
}

func (echoRuntime) Call(_ context.Context, _ graph.Node, action string, args json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "echo":
		return args, nil
	case "fail":
		return nil, errors.New("lms is not installed")
	}
	return nil, resolve.ErrNoCall
}

const echoBody = `{"type":"echo","title":"Echo","fields":{"text":"hi"},"position":{"x":0,"y":0},"inputs":{"host":[{"machine":"nSELF","node":"computer","port":"host"}]}}`

// newLiveFixture runs a real registry and engine behind the server.
func newLiveFixture(t *testing.T) (*fixture, *resolve.Registry) {
	t.Helper()
	reg := resolve.NewRegistry()
	if err := resolve.RegisterBuiltins(reg, self); err != nil {
		t.Fatal(err)
	}
	echo := graph.Type{Name: "echo", Title: "Echo", Plugin: "test",
		Inputs:  []graph.Port{{Name: "host", Type: "host"}},
		Outputs: []graph.Port{{Name: "status", Type: "status"}},
		Fields:  []graph.Field{{Name: "text", Widget: graph.WidgetText}}}
	if err := reg.Register(echo, echoRuntime{}); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir(), self, "alpha", reg)
	if err != nil {
		t.Fatal(err)
	}
	engine := resolve.New(resolve.Options{Self: self, Store: st, Registry: reg, Log: t.Logf})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); engine.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	f := newFixture(t, func(o *Options) { o.Store, o.Types, o.Engine = st, reg, engine })
	f.store = st
	return f, reg
}

func TestSnapshotCarriesTypesAndStates(t *testing.T) {
	f, reg := newLiveFixture(t)
	ch := f.stream("/api/v1/local/events")
	var snap struct {
		Nodes  []graph.Node
		Types  []graph.Type
		States map[string]resolve.State
	}
	if err := json.Unmarshal(nextEvent(t, ch, "snapshot").Data, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Types) != len(graph.Builtins())+1 || snap.Types[0].Name != "computer" || snap.Types[1].Name != "echo" || snap.States == nil {
		t.Fatalf("snapshot = %+v", snap)
	}

	status, raw := f.do("POST", "/api/v1/local/nodes", echoBody)
	if status != 201 {
		t.Fatalf("create: %d %s", status, raw)
	}
	var created graph.Node
	_ = json.Unmarshal(raw, &created)
	for {
		var up struct {
			ID    string
			State resolve.State
		}
		_ = json.Unmarshal(nextEvent(t, ch, "state").Data, &up)
		if up.ID != created.ID {
			continue
		}
		if out := up.State.Outputs["status"]; out.Type != "status" || string(out.Value) != `"hi"` || up.State.Status.State != "ok" {
			t.Fatalf("state = %+v", up.State)
		}
		break
	}

	reg.Unregister("echo")
	var types struct{ Types []graph.Type }
	_ = json.Unmarshal(nextEvent(t, ch, "types").Data, &types)
	if len(types.Types) != len(graph.Builtins()) {
		t.Fatalf("types after removing the plugin = %+v", types.Types)
	}
}

func TestPatchFieldsOverHTTP(t *testing.T) {
	f, _ := newLiveFixture(t)
	_, raw := f.do("POST", "/api/v1/local/nodes", echoBody)
	var created graph.Node
	_ = json.Unmarshal(raw, &created)
	status, raw := f.do("PATCH", "/api/v1/local/nodes/"+created.ID, `{"fields":{"text":"bye"}}`)
	var updated graph.Node
	_ = json.Unmarshal(raw, &updated)
	if status != 200 || updated.Fields["text"] != "bye" {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	if status, raw := f.do("PATCH", "/api/v1/local/nodes/"+created.ID, `{"fields":{"text":5}}`); status != 400 {
		t.Fatalf("wrong field type: %d %s", status, raw)
	}
}

func TestCallNode(t *testing.T) {
	f, _ := newLiveFixture(t)
	_, raw := f.do("POST", "/api/v1/local/nodes", echoBody)
	var created graph.Node
	_ = json.Unmarshal(raw, &created)
	base := "/api/v1/m/" + self + "/nodes/" + created.ID + "/call/"

	if status, raw := f.do("POST", base+"echo", `{"a":1}`); status != 200 || string(raw) != `{"a":1}` {
		t.Fatalf("echo: %d %s", status, raw)
	}
	// Not 502: Cloudflare replaces 502 bodies, which would hide the plugin's message.
	if status, raw := f.do("POST", base+"fail", ""); status != 422 || errCode(t, raw) != "action_failed" {
		t.Fatalf("fail: %d %s", status, raw)
	}
	if status, raw := f.do("POST", base+"nope", ""); status != 404 || errCode(t, raw) != "no_action" {
		t.Fatalf("unknown action: %d %s", status, raw)
	}
	if status, raw := f.do("POST", "/api/v1/local/nodes/computer/call/echo", ""); status != 404 || errCode(t, raw) != "no_action" {
		t.Fatalf("type without actions: %d %s", status, raw)
	}
	if status, _ := f.do("POST", base+"echo", `{not json`); status != 400 {
		t.Fatalf("bad body: %d", status)
	}
}

type countingMetrics struct{ subs chan struct{} }

func (c countingMetrics) Subscribe() (<-chan metrics.Snapshot, func()) {
	c.subs <- struct{}{}
	return make(chan metrics.Snapshot), func() {}
}

func TestEventsWithoutMetrics(t *testing.T) {
	m := countingMetrics{subs: make(chan struct{}, 4)}
	f := newFixture(t, func(o *Options) { o.Metrics = m })
	nextEvent(t, f.stream("/api/v1/local/events?metrics=0"), "snapshot")
	if len(m.subs) != 0 {
		t.Fatal("a stream that asked for no metrics started collecting them")
	}
	nextEvent(t, f.stream("/api/v1/local/events"), "snapshot")
	if len(m.subs) != 1 {
		t.Fatal("a plain stream did not start metrics")
	}
}
