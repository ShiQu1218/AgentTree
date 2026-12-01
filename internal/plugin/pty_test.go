package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proctree"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/session"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func TestPTYConfiguration(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model", Default: "default"}}, Inputs: []graph.Port{{Name: "workspace"}, {Name: "llm"}}}
	config := map[string]any{"command": "missing-agenttree-test-command", "install": "Install the test agent.", "args": []any{"--model={field.model}", "{input.llm.model}"}, "dir": "{input.workspace.path}", "env": map[string]any{"TEST": "{input.llm.model}"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	factory := NewPTYs(manager, nil, "A")
	rt, err := factory.Runtime(Manifest{}, NodeSpec{Type: typ, PTY: config}, "")
	if err != nil {
		t.Fatal(err)
	}
	p := rt.(*ptyRuntime)
	r := resolve.Request{Node: graph.Node{ID: "agent"}, Type: typ, Inputs: map[string][]resolve.Input{"workspace": {{Offer: marshal(map[string]string{"machine": "A", "path": t.TempDir()})}}}}
	s, err := p.spec(r)
	if err != nil || len(s.Command) != 2 || s.Command[1] != "--model=default" {
		t.Fatal(s, err)
	}
	for _, env := range s.Env {
		if strings.HasPrefix(env, "TEST=") {
			t.Fatal("empty env set")
		}
	}
	r.Inputs["workspace"][0].Ref.Machine = "B"
	if _, err = p.spec(r); err == nil || !strings.Contains(err.Error(), "same machine") {
		t.Fatal(err)
	}
	r.Inputs["workspace"][0].Ref.Machine = ""
	r.Inputs["workspace"][0].Offer = marshal(map[string]string{"machine": "B", "path": t.TempDir()})
	if _, err = p.spec(r); err == nil {
		t.Fatal("accepted remote offer")
	}
	r.Inputs["workspace"] = []resolve.Input{{Offer: marshal(map[string]string{"machine": "A", "path": t.TempDir()})}}
	if _, err = rt.Resolve(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Call(ctx, r.Node, "start", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, r.Node.ID)
	p.mu.Lock()
	message := p.nodes[r.Node.ID].err
	p.mu.Unlock()
	if !strings.Contains(message, "missing-agenttree-test-command") || !strings.Contains(message, "Install the test agent") {
		t.Fatal(message)
	}
	config["args"] = []any{"{field.typo}"}
	if _, err = factory.Runtime(Manifest{}, NodeSpec{Type: typ, PTY: config}, ""); err == nil {
		t.Fatal("unknown placeholder loaded")
	}
}

func TestPTYMCPConfigLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	dir := t.TempDir()
	typ := graph.Type{Name: "test.agent", Title: "Agent"}
	types := graph.Builtins()
	types[typ.Name] = typ
	st, err := store.Open(dir, "A", "Computer", types)
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.Create(graph.Node{Type: typ.Name, Title: "Agent"})
	if err != nil {
		t.Fatal(err)
	}
	factory := NewPTYs(manager, nil, "A")
	factory.DataDir = dir
	factory.Access = access.NewConsumer(dir, "A", st)
	go factory.Access.Run(ctx)
	rt, err := factory.Runtime(Manifest{}, NodeSpec{Type: typ, PTY: map[string]any{"mcp": true, "command": os.Args[0], "args": []string{"-test.run=^TestFakeAgent$", "--"}, "env": map[string]string{"AGENTTREE_FAKE_AGENT": "1"}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	p := rt.(*ptyRuntime)
	defer p.close()
	if _, err := p.Resolve(ctx, resolve.Request{Node: node, Type: typ}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Call(ctx, node, "start", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, node.ID)
	files, _ := filepath.Glob(filepath.Join(dir, "mcp-*.json"))
	if len(files) != 1 {
		t.Fatal("missing MCP config")
	}
	old := files[0]
	if err := manager.Close(node.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Call(ctx, node, "start", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, node.ID)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("previous config retained")
	}
	files, _ = filepath.Glob(filepath.Join(dir, "mcp-*.json"))
	if len(files) != 1 {
		t.Fatal("replacement MCP config missing")
	}
	before, _ := manager.Info(node.ID)
	factory.DataDir = filepath.Join(dir, "missing")
	if _, err := p.Call(ctx, node, "restart", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, node.ID)
	after, _ := manager.Info(node.ID)
	if !after.Running || !after.StartedAt.Equal(before.StartedAt) {
		t.Fatal("config write failure destroyed running session")
	}
	p.Remove(node.ID)
	files, _ = filepath.Glob(filepath.Join(dir, "mcp-*.json"))
	if len(files) != 0 {
		t.Fatal("session config retained after removal")
	}
}

func waitPTY(t *testing.T, p *ptyRuntime, id string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		p.mu.Lock()
		n := p.nodes[id]
		busy := n != nil && n.busy
		p.mu.Unlock()
		if !busy {
			return
		}
		select {
		case <-deadline:
			t.Fatal("agent action did not finish")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestFakeAgent(t *testing.T) {
	if os.Getenv("AGENTTREE_FAKE_AGENT") == "1" {
		cwd, _ := os.Getwd()
		raw, _ := json.Marshal(map[string]any{"args": os.Args, "cwd": cwd, "env": os.Getenv("AGENTTREE_MODEL")})
		os.Stdout.Write(append(raw, '\n'))
		var line string
		for {
			if _, err := fmt.Fscanln(os.Stdin, &line); err != nil {
				os.Exit(0)
			}
			fmt.Println("ECHO:" + line)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	typ := graph.Type{Fields: []graph.Field{{Name: "model", Default: "default"}}, Inputs: []graph.Port{{Name: "llm"}, {Name: "workspace"}}}
	spec := map[string]any{"command": os.Args[0], "args": []any{"-test.run=^TestFakeAgent$", "{field.model}"}, "dir": "{input.workspace.path}", "env": map[string]any{"AGENTTREE_FAKE_AGENT": "1", "AGENTTREE_MODEL": "{input.llm.model}"}}
	rt, err := NewPTYs(manager, nil, "A").Runtime(Manifest{}, NodeSpec{Type: typ, PTY: spec}, "")
	if err != nil {
		t.Fatal(err)
	}
	p := rt.(*ptyRuntime)
	dir := t.TempDir()
	r := resolve.Request{Node: graph.Node{ID: "agent", Fields: map[string]any{"model": "first"}}, Type: typ, Inputs: map[string][]resolve.Input{"workspace": {{Offer: marshal(map[string]string{"machine": "A", "path": dir})}}, "llm": {{Offer: marshal(map[string]string{"model": "first"})}}}}
	result, err := p.Resolve(ctx, r)
	if err != nil || len(result.Outputs["session"]) == 0 {
		t.Fatal(result, err)
	}
	if _, ok := manager.Info("agent"); ok {
		t.Fatal("Resolve started session")
	}
	if _, err = p.Call(ctx, r.Node, "start", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, "agent")
	client, err := manager.Attach("agent")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	output := readPTY(t, client, `"env":"first"`)
	expectedDir, _ := json.Marshal(dir)
	if !strings.Contains(output, string(expectedDir)) || !strings.Contains(output, `"first"]`) {
		t.Fatal(output)
	}
	if _, err = client.Write([]byte("hello\r\n")); err != nil {
		t.Fatal(err)
	}
	readPTY(t, client, "ECHO:hello")
	before, _ := manager.Info("agent")
	r.Node.Fields = map[string]any{"model": "second"}
	r.Inputs["llm"] = []resolve.Input{{Offer: marshal(map[string]string{"model": "second"})}}
	result, err = p.Resolve(ctx, r)
	if err != nil || result.Status.Message != "Restart to apply" {
		t.Fatal(result, err)
	}
	after, _ := manager.Info("agent")
	if !before.StartedAt.Equal(after.StartedAt) {
		t.Fatal("Resolve restarted agent")
	}
	if _, err = p.Call(ctx, r.Node, "restart", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, "agent")
	second, err := manager.Attach("agent")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	readPTY(t, second, `"env":"second"`)
	restarted, err := p.Resolve(ctx, r)
	var offer struct {
		Generation uint64
		Running    bool
	}
	if err != nil || json.Unmarshal(restarted.Outputs["session"], &offer) != nil || !offer.Running || offer.Generation <= before.Generation {
		t.Fatalf("restart did not advance the session offer: %s %v", restarted.Outputs["session"], err)
	}
	// Validate a restart before closing a session that may contain unsaved work.
	r.Node.Fields = map[string]any{"model": "unavailable"}
	r.Inputs["llm"] = nil
	result, err = p.Resolve(ctx, r)
	if err != nil || result.Status.State != resolve.StateError {
		t.Fatal(result, err)
	}
	current, _ := manager.Info("agent")
	if _, err = p.Call(ctx, r.Node, "restart", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, "agent")
	preserved, _ := manager.Info("agent")
	if !preserved.Running || !preserved.StartedAt.Equal(current.StartedAt) {
		t.Fatal("invalid restart destroyed a running session")
	}
	if _, err = p.Call(ctx, r.Node, "stop", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, "agent")
	if _, ok := manager.Info("agent"); ok {
		t.Fatal("session remains")
	}
}

func readPTY(t *testing.T, c *session.Client, want string) string {
	t.Helper()
	var out strings.Builder
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-c.Events:
			out.Write(event.Data)
			if strings.Contains(out.String(), want) {
				return out.String()
			}
		case <-timer.C:
			t.Fatalf("waiting for %q: %s", want, out.String())
		}
	}
}

func TestBackendPTYOwnership(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	b := &backend{ptys: manager, nodes: map[string]bool{"owned": true}, children: map[string]*proctree.Process{}, logs: &Logs{}}
	spec := marshal(map[string]any{"id": "foreign", "command": []string{os.Args[0]}})
	if _, err := b.handle(ctx, "host.pty.open", spec); err == nil {
		t.Fatal("opened foreign node")
	}
	if _, err := b.handle(ctx, "host.pty.close", marshal(map[string]string{"id": "foreign"})); err == nil {
		t.Fatal("closed foreign node")
	}
	spec = marshal(map[string]any{"id": "owned", "command": []string{os.Args[0], "-test.run=^TestFakeAgent$"}, "env": []string{"AGENTTREE_FAKE_AGENT=1"}})
	if _, err := b.handle(ctx, "host.pty.open", spec); err != nil {
		t.Fatal(err)
	}
	if info, ok := manager.Info("owned"); !ok || !info.Running {
		t.Fatal(info, ok)
	}
	if _, err := b.handle(ctx, "host.pty.close", marshal(map[string]string{"id": "owned"})); err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.Info("owned"); ok {
		t.Fatal("close retained session")
	}
	if _, err := b.handle(ctx, "host.pty.open", spec); err != nil {
		t.Fatal(err)
	}
	b.Remove("owned")
	if _, ok := manager.Info("owned"); ok {
		t.Fatal("remove retained session")
	}
	b.nodes["owned"] = true
	if _, err := b.handle(ctx, "host.pty.open", spec); err != nil {
		t.Fatal(err)
	}
	b.stopChildren()
	if _, ok := manager.Info("owned"); ok {
		t.Fatal("shutdown retained session")
	}
}

func TestPTYReloadAndRemoval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	factory := NewPTYs(manager, nil, "A")
	typ := graph.Type{Name: "test.agent", Title: "Agent", Plugin: "test", Fields: []graph.Field{{Name: "model", Widget: "text", Default: "default"}}}
	block := map[string]any{"command": os.Args[0], "args": []any{"-test.run=^TestFakeAgent$", "initial"}, "env": map[string]any{"AGENTTREE_FAKE_AGENT": "1"}}
	runtime, err := factory.Runtime(Manifest{}, NodeSpec{Type: typ, PTY: block}, "plugin-dir")
	if err != nil {
		t.Fatal(err)
	}
	p := runtime.(*ptyRuntime)
	r := resolve.Request{Node: graph.Node{ID: "agent"}, Type: typ}
	if _, err = p.Resolve(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Call(ctx, r.Node, "start", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, "agent")
	before, _ := manager.Info("agent")
	block["args"] = []any{"-test.run=^TestFakeAgent$", "updated"}
	replacement, err := factory.Runtime(Manifest{}, NodeSpec{Type: typ, PTY: block}, "plugin-dir")
	if err != nil {
		t.Fatal(err)
	}
	// A factory call alone (before the host accepts a manifest) must preserve the active runtime.
	result, err := p.Resolve(ctx, r)
	if err != nil || result.Status.Message != "" {
		t.Fatal(result, err)
	}
	next := replacement.(*ptyRuntime)
	result, err = next.Resolve(ctx, r)
	if err != nil || result.Status.Message != "Restart to apply" {
		t.Fatal(result, err)
	}
	after, _ := manager.Info("agent")
	if !before.StartedAt.Equal(after.StartedAt) {
		t.Fatal("reload restarted session")
	}
	if _, err = next.Call(ctx, r.Node, "restart", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, next, "agent")
	next.mu.Lock()
	got := next.nodes["agent"].started.Command
	next.mu.Unlock()
	if got[len(got)-1] != "updated" {
		t.Fatal(got)
	}
	factory.removeType("plugin-dir", typ.Name)
	if _, ok := manager.Info("agent"); ok {
		t.Fatal("unloaded plugin retained session")
	}
	if _, err = next.Call(ctx, r.Node, "start", nil); err == nil {
		t.Fatal("unloaded runtime allowed start")
	}
	if _, err = next.Resolve(ctx, r); err == nil {
		t.Fatal("unloaded runtime revived node")
	}
}

func TestPTYVariantsAndModels(t *testing.T) {
	typ := graph.Type{Fields: []graph.Field{{Name: "model", Default: "default"}}, Inputs: []graph.Port{{Name: "llm"}}}
	block := map[string]any{"command": os.Args[0], "when": map[string]any{"{input.llm.model}": map[string]any{
		"args": []any{"--model={input.llm.model}"}, "env": map[string]any{"BASE": "{input.llm.apiBase}", "MODEL": "{input.llm.model}", "EMPTY": "{input.llm.absent}"},
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	runtime, err := NewPTYs(manager, nil, "A").Runtime(Manifest{}, NodeSpec{Type: typ, PTY: block}, "")
	if err != nil {
		t.Fatal(err)
	}
	p := runtime.(*ptyRuntime)
	r := resolve.Request{Node: graph.Node{ID: "agent", Fields: map[string]any{"model": "default"}}, Type: typ, Inputs: map[string][]resolve.Input{"llm": {
		{Offer: marshal(map[string]string{"model": "first", "apiBase": "http://127.0.0.1:1111", "apiRoot": "http://127.0.0.1:1111"})},
		{Offer: marshal(map[string]string{"model": "second", "apiBase": "http://127.0.0.1:2222", "apiRoot": "http://127.0.0.1:2222"})},
		{Offer: nil},
		{Offer: marshal(map[string]string{"model": "first"})},
	}}}
	s, err := p.spec(r)
	if err != nil || len(s.Command) != 1 || len(s.Env) != 0 {
		t.Fatal(s, err)
	}
	if _, err = p.Resolve(ctx, r); err != nil {
		t.Fatal(err)
	}
	models, err := p.Call(ctx, r.Node, "models", nil)
	if err != nil || string(models) != `["default","first","second"]` {
		t.Fatal(string(models), err)
	}
	r.Node.Fields = map[string]any{"model": "second"}
	s, err = p.spec(r)
	if err != nil || len(s.Command) != 2 || s.Command[1] != "--model=second" || strings.Join(s.Env, "|") != "BASE=http://127.0.0.1:2222|MODEL=second" {
		t.Fatal(s, err)
	}
	r.Node.Fields = map[string]any{"model": "unavailable"}
	if _, err = p.spec(r); err == nil {
		t.Fatal("silently used agent default for an unavailable model")
	}
	r.Inputs["llm"] = nil
	if _, err = p.spec(r); err == nil {
		t.Fatal("silently used agent default after model wire removal")
	}
}

func TestHostReloadRetiresPTYWhenKindChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := session.New(ctx)
	defer manager.Shutdown()
	registry := resolve.NewRegistry()
	factory := NewPTYs(manager, nil, "A")
	dir := t.TempDir()
	host := NewHost(registry, dir, map[string]Kind{"pty": factory})
	defer host.Close()
	command, _ := json.Marshal(os.Args[0])
	writePlugin(t, dir, "agent", fmt.Sprintf("name: agent\nnodes:\n  - type: agent.node\n    title: Agent\n    pty:\n      command: %s\n      args: ['-test.run=^TestFakeAgent$']\n      env: {AGENTTREE_FAKE_AGENT: '1'}\n", command))
	if err := host.Reload("agent"); err != nil {
		t.Fatal(err)
	}
	p := factory.runtimes[filepath.Join(dir, "plugins", "agent")+"/agent.node"]
	typ, _ := registry.Type("agent.node")
	r := resolve.Request{Node: graph.Node{ID: "one", Type: typ.Name}, Type: typ}
	if _, err := p.Resolve(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Call(ctx, r.Node, "start", nil); err != nil {
		t.Fatal(err)
	}
	waitPTY(t, p, "one")
	if info, ok := manager.Info("one"); !ok || !info.Running {
		t.Fatal(info, ok)
	}
	writePlugin(t, dir, "agent", "name: agent\nnodes:\n  - type: agent.node\n    title: Replacement\n")
	if err := host.Reload("agent"); err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.Info("one"); ok {
		t.Fatal("a replaced PTY kind retained its process")
	}
}
