package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

func TestManifestNodeOverHTTP(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "plugins", "test")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := "name: test\nnodes:\n  - type: test.engine\n    title: Test\n    inputs: [{name: host, type: host}]\n    outputs: [{name: llm, type: llm}]\n    fields: [{name: enabled, widget: toggle, default: false}]\n    process: {start: tool, health: 'http://127.0.0.1:1234/health'}\n"
	if err := os.WriteFile(filepath.Join(folder, "plugin.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	previous := testSetup
	testSetup = func(_ context.Context, c Core) error {
		h := plugin.NewHost(c.Registry, c.DataDir, nil)
		if errs := h.LoadAll(); len(errs) != 0 {
			return errs[0]
		}
		return nil
	}
	defer func() { testSetup = previous }()
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	r := start(t, fake, freePort(t), dir)
	defer r.stop()
	ch := r.events()
	waitEvent(t, ch, "snapshot", func(e event.Event) bool { return e.Type == "snapshot" })
	status, raw := r.do("POST", "/api/v1/m/nA/nodes", `{"type":"test.engine","title":"Engine","inputs":{"host":[{"machine":"nA","node":"computer","port":"host"}]}}`)
	if status != 201 {
		t.Fatalf("create: %d %s", status, raw)
	}
	var node graph.Node
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, "unsupported plugin error", func(e event.Event) bool {
		var update struct {
			ID    string
			State resolve.State
		}
		if e.Type != "state" {
			return false
		}
		if err := json.Unmarshal(e.Data, &update); err != nil {
			t.Fatal(err)
		}
		return update.ID == node.ID && update.State.Status.State == "error" && strings.Contains(update.State.Status.Message, "needs a newer AgentTree: process")
	})
	if status, raw := r.do("PATCH", "/api/v1/m/nA/nodes/"+node.ID, `{"fields":{"enabled":true}}`); status != 200 {
		t.Fatalf("edit: %d %s", status, raw)
	}
}
