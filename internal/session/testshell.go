package session

import (
	"context"
	"encoding/json"
	"os"
	"runtime"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

type shellRuntime struct {
	manager *Manager
	self    string
}

// RegisterTestShell is enabled only by daemon.Options.TestShell, never by the CLI.
func RegisterTestShell(registry *resolve.Registry, m *Manager, self string) error {
	return registry.Register(graph.Type{Name: "test.shell", Title: "Test shell", Plugin: "test", Inputs: []graph.Port{{Name: "host", Type: "host"}}, Outputs: []graph.Port{{Name: "session", Type: "session"}}, Fields: []graph.Field{{Name: "running", Widget: graph.WidgetToggle, Label: "Running", Default: false}}}, &shellRuntime{m, self})
}
func (r *shellRuntime) Resolve(ctx context.Context, request resolve.Request) (resolve.Result, error) {
	if request.Node.Fields["running"] != true {
		_ = r.manager.Close(request.Node.ID)
		return resolve.Result{}, nil
	}
	shell := os.Getenv("SHELL")
	args := []string{shell}
	if runtime.GOOS == "windows" {
		args = []string{"powershell.exe", "-NoLogo", "-NoProfile"}
	} else if shell == "" {
		args = []string{"/bin/sh"}
	}
	if err := r.manager.Open(request.Node.ID, Spec{Command: args, Cols: 80, Rows: 25}); err != nil {
		return resolve.Result{}, err
	}
	offer, _ := json.Marshal(map[string]string{"machine": r.self, "sessionId": request.Node.ID})
	return resolve.Result{Outputs: map[string]json.RawMessage{"session": offer}}, nil
}
func (r *shellRuntime) Remove(id string) { _ = r.manager.Close(id) }
