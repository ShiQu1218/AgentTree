package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// engineAndAgent registers a fake engine that offers its model, and a fake
// agent that reports the model it was offered as its status message.
func engineAndAgent(_ context.Context, c Core) error {
	engine := graph.Type{Name: "test.engine", Title: "Engine", Plugin: "test",
		Inputs:  []graph.Port{{Name: "host", Type: "host"}},
		Outputs: []graph.Port{{Name: "llm", Type: "llm"}},
		Fields:  []graph.Field{{Name: "model", Widget: graph.WidgetText}}}
	agent := graph.Type{Name: "test.agent", Title: "Agent", Plugin: "test",
		Inputs: []graph.Port{{Name: "host", Type: "host"}, {Name: "llm", Type: "llm"}}}
	err := c.Registry.Register(engine, resolve.RuntimeFunc(func(_ context.Context, r resolve.Request) (resolve.Result, error) {
		offer, _ := json.Marshal(map[string]any{"model": r.Node.Fields["model"], "from": c.Self})
		return resolve.Result{Outputs: map[string]json.RawMessage{"llm": offer}}, nil
	}))
	if err != nil {
		return err
	}
	return c.Registry.Register(agent, resolve.RuntimeFunc(func(_ context.Context, r resolve.Request) (resolve.Result, error) {
		for _, in := range r.Inputs["llm"] {
			if in.Offer != nil {
				return resolve.Result{Status: resolve.Status{State: resolve.StateOK, Message: string(in.Offer)}}, nil
			}
		}
		return resolve.Result{Status: resolve.Status{State: resolve.StateOK, Message: "no model"}}, nil
	}))
}

func createdID(t *testing.T, status int, raw []byte) string {
	t.Helper()
	var n graph.Node
	if err := json.Unmarshal(raw, &n); err != nil || status != 201 {
		t.Fatalf("create: status %d, body %s", status, raw)
	}
	return n.ID
}

// An engine on B is wired to an agent on A. The agent must receive B's offer,
// follow its changes, and report offline-input when B goes away.
func TestOfferCrossesMachines(t *testing.T) {
	testSetup = engineAndAgent
	defer func() { testSetup = nil }()
	a, b, _, _ := pair(t)
	eventually(t, "A sees B online", func() bool { return stateOf(a.machines(), "nB") == "online" })

	status, raw := a.do("POST", "/api/v1/m/nB/nodes", `{"type":"test.engine","title":"Engine","fields":{"model":"m1"},"inputs":{"host":[{"machine":"nB","node":"computer","port":"host"}]}}`)
	engine := createdID(t, status, raw)
	status, raw = a.do("POST", "/api/v1/m/nA/nodes", fmt.Sprintf(
		`{"type":"test.agent","title":"Agent","inputs":{"host":[{"machine":"nA","node":"computer","port":"host"}],"llm":[{"machine":"nB","node":%q,"port":"llm"}]}}`, engine))
	agent := createdID(t, status, raw)

	ch := a.events()
	agentState := func(want func(resolve.State) bool) func(event.Event) bool {
		return func(e event.Event) bool {
			if e.Machine != "nA" {
				return false
			}
			var st resolve.State
			switch e.Type {
			case "snapshot":
				var data struct{ States map[string]resolve.State }
				_ = json.Unmarshal(e.Data, &data)
				st = data.States[agent]
			case "state":
				var data struct {
					ID    string
					State resolve.State
				}
				_ = json.Unmarshal(e.Data, &data)
				if data.ID != agent {
					return false
				}
				st = data.State
			default:
				return false
			}
			return want(st)
		}
	}
	waitEvent(t, ch, "agent on A receives the offer from B", agentState(func(st resolve.State) bool {
		return st.Status.Message == `{"from":"nB","model":"m1"}`
	}))
	// The canvas on A also sees the state of B's engine.
	ch2 := a.events()
	waitEvent(t, ch2, "B's types and states reach A's canvas", func(e event.Event) bool {
		var data struct {
			Types  []graph.Type
			States map[string]resolve.State
		}
		_ = json.Unmarshal(e.Data, &data)
		return e.Type == "snapshot" && e.Machine == "nB" && len(data.Types) == len(graph.Builtins())+2 && data.States[engine].Outputs["llm"].Type == "llm"
	})

	if status, raw := a.do("PATCH", "/api/v1/m/nB/nodes/"+engine, `{"fields":{"model":"m2"}}`); status != 200 {
		t.Fatalf("patch: status %d, body %s", status, raw)
	}
	waitEvent(t, ch, "agent follows the new offer", agentState(func(st resolve.State) bool {
		return st.Status.Message == `{"from":"nB","model":"m2"}`
	}))

	b.stop()
	waitEvent(t, ch, "agent reports its input offline", agentState(func(st resolve.State) bool {
		return st.Status.State == resolve.StateOfflineInput && st.Status.Message == "no model"
	}))
}
