package plugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func writePlugin(t *testing.T, dataDir, name, body string) {
	t.Helper()
	dir := filepath.Join(dataDir, "plugins", name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestHostLifecycle(t *testing.T) {
	reg := resolve.NewRegistry()
	if err := resolve.RegisterBuiltins(reg, "self"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	h := NewHost(reg, dir, nil)
	if errs := h.LoadAll(); len(errs) != 0 {
		t.Fatal(errs)
	}
	writePlugin(t, dir, "good", "name: good\nversion: 1\nnodes:\n  - {type: good.old, title: Old}\n")
	writePlugin(t, dir, "bad", "name: bad\ntypo: true\n")
	if errs := h.LoadAll(); len(errs) != 1 {
		t.Fatalf("errors = %v", errs)
	}
	if _, ok := reg.Type("good.old"); !ok {
		t.Fatal("good plugin missing")
	}
	infos := h.Plugins()
	if len(infos) != 2 || infos[0].Name != "bad" || infos[0].Error == "" || infos[1].Version != "1" {
		t.Fatalf("plugins = %+v", infos)
	}
	infos[1].Types[0] = "changed"
	if h.Plugins()[1].Types[0] != "good.old" {
		t.Fatal("Plugins exposed mutable host state")
	}
	writePlugin(t, dir, "good", "name: good\nnodes: [{type: other.engine}]\n")
	if err := h.Reload("good"); err == nil {
		t.Fatal("invalid reload succeeded")
	}
	if _, ok := reg.Type("good.old"); !ok {
		t.Fatal("failed reload removed a working type")
	}
	writePlugin(t, dir, "good", "name: good\nversion: 2\nnodes:\n  - {type: good.new, title: New}\n")
	ch, stop := reg.Subscribe()
	defer stop()
	if err := h.Reload("good"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Fatal("reload did not notify subscribers")
	}
	if _, ok := reg.Type("good.old"); ok {
		t.Fatal("removed type still registered")
	}
	if _, ok := reg.Type("good.new"); !ok {
		t.Fatal("new type missing")
	}
	if info := h.Plugins()[1]; info.Error != "" || info.Version != "2" {
		t.Fatalf("info = %+v", info)
	}
	h.Remove("good")
	if _, ok := reg.Type("good.new"); ok {
		t.Fatal("Remove kept type")
	}
	if err := h.Reload("../outside"); err == nil {
		t.Fatal("accepted path traversal")
	}
}

func TestLoadAllReportsInvalidFolder(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "Invalid", "name: Invalid\n")
	h := NewHost(resolve.NewRegistry(), dir, nil)
	if errs := h.LoadAll(); len(errs) != 1 {
		t.Fatalf("errors = %v", errs)
	}
	if list := h.Plugins(); len(list) != 1 || list[0].Name != "Invalid" || list[0].Error == "" {
		t.Fatalf("plugins = %+v", list)
	}
}

type testKind struct {
	calls int
	fail  bool
}

func (k *testKind) Runtime(m Manifest, n NodeSpec, dir string) (resolve.Runtime, error) {
	k.calls++
	if m.Name != "test" || n.Type.Name != "test.node" || filepath.Base(dir) != "test" {
		return nil, fmt.Errorf("wrong factory arguments")
	}
	if k.fail {
		return nil, fmt.Errorf("cannot build runtime")
	}
	return resolve.RuntimeFunc(func(context.Context, resolve.Request) (resolve.Result, error) { return resolve.Result{}, nil }), nil
}

func TestKinds(t *testing.T) {
	for _, kind := range []string{"process", "pty", "backend"} {
		t.Run(kind, func(t *testing.T) {
			reg := resolve.NewRegistry()
			dir := t.TempDir()
			block := ""
			if kind != "backend" {
				block = "    " + kind + ": {}\n"
			}
			if kind == "process" {
				block = "    process: {start: tool, health: 'http://127.0.0.1:1234/health'}\n"
			}
			writePlugin(t, dir, "test", "name: test\nnodes:\n  - type: test.node\n    title: Test\n"+block)
			k := &testKind{}
			h := NewHost(reg, dir, map[string]Kind{kind: k})
			if err := h.Reload("test"); err != nil {
				t.Fatal(err)
			}
			if k.calls != 1 {
				t.Fatalf("factory calls = %d", k.calls)
			}
			k.fail = true
			if err := h.Reload("test"); err == nil {
				t.Fatal("runtime error ignored")
			}
			if h.Plugins()[0].Error == "" {
				t.Fatal("runtime error missing from inventory")
			}
		})
	}
}

func TestHostRefusesOtherOwners(t *testing.T) {
	for _, name := range []string{"load", "other.node", "test.node"} {
		t.Run(name, func(t *testing.T) {
			reg := resolve.NewRegistry()
			rt := resolve.RuntimeFunc(func(context.Context, resolve.Request) (resolve.Result, error) { return resolve.Result{}, nil })
			original := graph.Type{Name: name, Title: "Original", Plugin: "other"}
			if name == "load" {
				original.Plugin = ""
			}
			if err := reg.Register(original, rt); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			writePlugin(t, dir, "test", fmt.Sprintf("name: test\nnodes: [{type: %s, title: Replacement}]\n", name))
			h := NewHost(reg, dir, nil)
			if err := h.Reload("test"); err == nil {
				t.Fatal("stole another owner's type")
			}
			if got, _ := reg.Type(name); got.Title != "Original" {
				t.Fatal("original type changed")
			}
			if !strings.Contains(h.Plugins()[0].Error, "plugin.yaml") {
				t.Fatal("error lacks file")
			}
			h.Remove("test")
			if _, ok := reg.Type(name); !ok {
				t.Fatal("Remove deleted another owner's type")
			}
		})
	}
}
