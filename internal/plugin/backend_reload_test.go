package plugin

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

const twoBackendNodes = "  - type: echo.node\n    title: Echo\n  - type: echo.other\n    title: Other\n"

func backendReloadHost(t *testing.T) (*Host, *Backends, string, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	reg := resolve.NewRegistry()
	data := t.TempDir()
	k := NewBackends(ctx, nil)
	h := NewHost(reg, data, map[string]Kind{"backend": k, "process": failingInstallKind{}})
	t.Cleanup(func() { _ = h.Close() })
	writePlugin(t, data, "echo", "name: echo\nbackend:\n  command: [first]\nnodes:\n"+twoBackendNodes)
	if err := h.Reload("echo"); err != nil {
		t.Fatal(err)
	}
	return h, k, data, filepath.Join(data, "plugins", "echo")
}

func TestFailedReloadKeepsActiveBackend(t *testing.T) {
	h, k, data, dir := backendReloadHost(t)
	active := k.plugins[dir]
	// The changed backend command is staged, then a later node fails to build.
	writePlugin(t, data, "echo", "name: echo\nbackend:\n  command: [second]\nnodes:\n"+twoBackendNodes+"  - type: echo.tool\n    title: Tool\n    process: {start: tool, health: 'http://127.0.0.1:1234/health'}\n")
	if err := h.Reload("echo"); err == nil || !strings.Contains(err.Error(), "runtime failed") {
		t.Fatalf("reload must fail while building the later node: %v", err)
	}
	if k.plugins[dir] != active || active.ctx.Err() != nil {
		t.Fatal("failed reload closed or replaced the active backend")
	}
	if len(k.staged) != 0 {
		t.Fatal("failed reload left a candidate backend")
	}
	for _, typ := range []string{"echo.node", "echo.other"} {
		if _, ok := h.registry.Type(typ); !ok {
			t.Fatalf("type %s lost", typ)
		}
	}
}

func TestReloadRetiresReplacedAndRemovedBackends(t *testing.T) {
	h, k, data, dir := backendReloadHost(t)
	first := k.plugins[dir]
	writePlugin(t, data, "echo", "name: echo\nbackend:\n  command: [second]\nnodes:\n"+twoBackendNodes)
	if err := h.Reload("echo"); err != nil {
		t.Fatal(err)
	}
	second := k.plugins[dir]
	if second == first || first.ctx.Err() == nil || second.ctx.Err() != nil || second.command[0] != "second" {
		t.Fatal("changed command did not replace and close the old backend")
	}
	writePlugin(t, data, "echo", "name: echo\nnodes:\n"+twoBackendNodes)
	if err := h.Reload("echo"); err != nil {
		t.Fatal(err)
	}
	if k.plugins[dir] != nil || second.ctx.Err() == nil {
		t.Fatal("removing backend left the old backend running")
	}
}

func TestBackendNodesShareOneCandidate(t *testing.T) {
	_, k, _, dir := backendReloadHost(t)
	m := Manifest{Backend: &BackendSpec{Command: []string{"third"}}}
	a, err := k.Runtime(m, NodeSpec{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := k.Runtime(m, NodeSpec{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if a != b || a == resolve.Runtime(k.plugins[dir]) {
		t.Fatal("backend nodes of one reload must share one staged candidate")
	}
	k.discard(dir)
}

func TestFailedFirstLoadLeavesNoBackend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	k := NewBackends(ctx, nil)
	dir := filepath.Join(data, "plugins", "echo")
	var candidate *backend
	// The failing node runs after the backend nodes, so the candidate is staged by then.
	failing := kindFunc(func(Manifest, NodeSpec, string) (resolve.Runtime, error) {
		candidate = k.staged[dir]
		return nil, errors.New("runtime failed")
	})
	h := NewHost(resolve.NewRegistry(), data, map[string]Kind{"backend": k, "process": failing})
	defer h.Close()
	writePlugin(t, data, "echo", "name: echo\nbackend:\n  command: [first]\nnodes:\n"+twoBackendNodes+"  - type: echo.tool\n    title: Tool\n    process: {start: tool, health: 'http://127.0.0.1:1234/health'}\n")
	if err := h.Reload("echo"); err == nil || !strings.Contains(err.Error(), "runtime failed") {
		t.Fatalf("first load must fail while building the later node: %v", err)
	}
	if k.plugins[dir] != nil || k.staged[dir] != nil {
		t.Fatal("failed first load left a backend behind")
	}
	if candidate == nil || candidate.ctx.Err() == nil {
		t.Fatal("the candidate backend of a failed first load was not closed")
	}
}

type kindFunc func(Manifest, NodeSpec, string) (resolve.Runtime, error)

func (f kindFunc) Runtime(m Manifest, n NodeSpec, dir string) (resolve.Runtime, error) {
	return f(m, n, dir)
}
