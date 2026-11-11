package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type backendFixture struct {
	ctx    context.Context
	engine *resolve.Engine
	host   *Host
	k      *Backends
	nodes  []graph.Node
	dir    string
}

func newBackendFixture(t *testing.T, command []string) *backendFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	reg := resolve.NewRegistry()
	if err := resolve.RegisterBuiltins(reg, "self"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	st, err := store.Open(dir, "self", "test", reg)
	if err != nil {
		t.Fatal(err)
	}
	e := resolve.New(resolve.Options{Self: "self", Store: st, Registry: reg})
	k := NewBackends(ctx, e)
	h := NewHost(reg, dir, map[string]Kind{"backend": k})
	commandJSON, _ := json.Marshal(command)
	writePlugin(t, dir, "echo", fmt.Sprintf("name: echo\nbackend:\n  command: %s\nnodes:\n  - type: echo.node\n    title: Echo\n    outputs: [{name: echo, type: status}]\n  - type: echo.other\n    title: Other\n    outputs: [{name: echo, type: status}]\n", commandJSON))
	if err := h.Reload("echo"); err != nil {
		t.Fatal(err)
	}
	f := &backendFixture{ctx: ctx, engine: e, host: h, k: k, dir: filepath.Join(dir, "plugins", "echo")}
	b := k.plugins[f.dir]
	if b.done != nil {
		t.Fatal("backend started while loading")
	}
	for _, typ := range []string{"echo.node", "echo.other"} {
		n, err := st.Create(graph.Node{Type: typ, Title: typ})
		if err != nil {
			t.Fatal(err)
		}
		f.nodes = append(f.nodes, n)
	}
	done := make(chan struct{})
	go func() { defer close(done); e.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		if err := h.Close(); err != nil {
			t.Error(err)
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.session != nil || len(b.children) != 0 {
			t.Error("backend did not finish shutdown")
		}
		if b.done != nil {
			select {
			case <-b.done:
			default:
				t.Error("backend supervisor still running")
			}
		}
		waitFor(t, "no backend goroutines after Host.Close", func() bool {
			stack := make([]byte, 1<<20)
			stack = stack[:runtime.Stack(stack, true)]
			return !bytes.Contains(stack, []byte("internal/plugin.(*backend).")) && !bytes.Contains(stack, []byte("internal/proctree.Start.func"))
		})
	})
	for _, n := range f.nodes {
		waitFor(t, "node ready", func() bool { return f.state(n.ID).Status.State == resolve.StateOK })
	}
	return f
}

func (f *backendFixture) state(id string) resolve.State {
	states, _, stop := f.engine.Subscribe()
	stop()
	return states[id]
}
func (f *backendFixture) call(t *testing.T, name string, args string) (json.RawMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	return f.engine.Call(ctx, f.nodes[0].ID, name, json.RawMessage(args))
}

func TestBackend(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "echo-backend")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", exe, "./testdata/echo-backend")
	proc.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	f := newBackendFixture(t, []string{exe})
	var first struct {
		PID int
		Dir string
	}
	if err := json.Unmarshal(f.state(f.nodes[0].ID).Outputs["echo"].Value, &first); err != nil {
		t.Fatal(err)
	}
	var second struct{ PID int }
	_ = json.Unmarshal(f.state(f.nodes[1].ID).Outputs["echo"].Value, &second)
	if first.PID != second.PID || first.Dir != f.dir {
		t.Fatalf("not shared or wrong cwd: %+v %+v", first, second)
	}
	if got, err := f.call(t, "echo", `{"hello":"world"}`); err != nil || string(got) != `{"hello":"world"}` {
		t.Fatalf("call: %s %v", got, err)
	}
	for _, name := range []string{"malformed", "oversized", "unknown", "foreign"} {
		if _, err := f.call(t, name, "null"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := f.call(t, "echo", "true"); err != nil {
		t.Fatal("protocol did not recover", err)
	}
	if _, err := f.call(t, "log", "null"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both log streams", func() bool {
		lines := strings.Join(f.k.Logs.Lines(f.nodes[0].ID), "\n")
		return strings.Contains(lines, "node line") && strings.Contains(lines, "stderr line")
	})
	if _, err := f.call(t, "emit", "null"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "emit", func() bool { return string(f.state(f.nodes[0].ID).Outputs["echo"].Value) == `"emitted"` })
	ctx, cancel := context.WithTimeout(f.ctx, 50*time.Millisecond)
	if _, err := f.engine.Call(ctx, f.nodes[0].ID, "hang", nil); err == nil {
		t.Fatal("missing context error")
	}
	cancel()
	b := f.k.plugins[f.dir]
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	s.mu.Lock()
	pending := len(s.pending)
	s.mu.Unlock()
	if pending != 0 {
		t.Fatal("timed out request leaked")
	}
	raw, err := f.call(t, "start", "null")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.call(t, "start", "null"); err != nil || string(raw) != string(again) {
		t.Fatal("process start is not idempotent")
	}
	if _, err := f.call(t, "stop", "null"); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	children := len(b.children)
	b.mu.Unlock()
	if children != 0 {
		t.Fatal("stop kept child")
	}
	_, _ = f.call(t, "start", "null")
	if _, err := f.call(t, "crash", "null"); err == nil {
		t.Fatal("crash was not reported")
	}
	for _, n := range f.nodes {
		waitFor(t, "crash status", func() bool {
			return strings.Contains(f.state(n.ID).Status.Message, "echo backend crashed deliberately")
		})
	}
	for _, n := range f.nodes {
		waitFor(t, "recovery", func() bool { return f.state(n.ID).Status.State == resolve.StateOK })
	}
	var restarted struct{ PID int }
	_ = json.Unmarshal(f.state(f.nodes[0].ID).Outputs["echo"].Value, &restarted)
	if restarted.PID == first.PID {
		t.Fatal("backend was not restarted")
	}
	b.mu.Lock()
	children = len(b.children)
	b.mu.Unlock()
	if children != 0 {
		t.Fatal("crash kept owned child")
	}
	if _, err := f.call(t, "log", "null"); err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(restarted.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = process.Release()
	for _, n := range f.nodes {
		waitFor(t, "external kill status", func() bool {
			return f.state(n.ID).Status.State == resolve.StateError && strings.Contains(f.state(n.ID).Status.Message, "stderr line")
		})
	}
	for _, n := range f.nodes {
		waitFor(t, "external kill recovery", func() bool { return f.state(n.ID).Status.State == resolve.StateOK })
	}
	_, _ = f.call(t, "start", "null")
	b.Remove(f.nodes[0].ID)
	b.mu.Lock()
	children = len(b.children)
	owned := b.nodes[f.nodes[0].ID]
	b.mu.Unlock()
	if children != 0 || owned {
		t.Fatal("remove kept node resources")
	}
	ctx, cancel = context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	removed, err := f.engine.Call(ctx, f.nodes[1].ID, "removed", nil)
	if err != nil || string(removed) != string(marshal(f.nodes[0].ID)) {
		t.Fatalf("remove notification: %s %v", removed, err)
	}
	if _, err := f.engine.Call(ctx, f.nodes[1].ID, "start", nil); err != nil {
		t.Fatal(err)
	}
	if err := f.host.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRPCValidation(t *testing.T) {
	for _, tc := range []struct {
		name, line string
		code       int
	}{
		{"syntax", "{broken", -32700},
		{"array", "[]", -32600},
		{"version", `{"jsonrpc":"1.0","id":1,"method":"host.log"}`, -32600},
		{"id", `{"jsonrpc":"2.0","id":{},"method":"host.log"}`, -32600},
		{"unknown", `{"jsonrpc":"2.0","id":"host","method":"host.unknown"}`, -32601},
		{"params", `{"jsonrpc":"2.0","id":2,"method":"host.log","params":false}`, -32602},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &rpcSession{ctx: context.Background(), out: make(chan rpcMessage, 1)}
			b := &backend{}
			b.read(context.Background(), s, strings.NewReader(tc.line+"\n"))
			select {
			case reply := <-s.out:
				if reply.Error == nil || reply.Error.Code != tc.code {
					t.Fatalf("reply: %+v", reply)
				}
			default:
				t.Fatal("missing protocol error")
			}
		})
	}
}

func TestBackendInputJSON(t *testing.T) {
	got := marshal(backendInput{Ref: graph.Ref{Machine: "self", Node: "source", Port: "out"}, Offer: json.RawMessage(`{"model":"test"}`), Offline: true})
	if string(got) != `{"ref":{"machine":"self","node":"source","port":"out"},"offer":{"model":"test"},"offline":true}` {
		t.Fatalf("input: %s", got)
	}
}

func TestRPCLineLimit(t *testing.T) {
	for _, size := range []int{maxLine, maxLine + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			var lines [][]byte
			_ = readLines(strings.NewReader(strings.Repeat("x", size)+"\nvalid\n"), func(line []byte) { lines = append(lines, append([]byte{}, line...)) })
			if len(lines) != 2 || string(lines[1]) != "valid" {
				t.Fatal("lost line framing")
			}
			if size == maxLine && len(lines[0]) != maxLine {
				t.Fatal("rejected exact limit")
			}
			if size > maxLine && len(lines[0]) != 0 {
				t.Fatal("accepted oversized line")
			}
		})
	}
}

func TestChildLogWriter(t *testing.T) {
	logs := &Logs{}
	w := &nodeLogWriter{logs: logs, id: "node"}
	for _, part := range []string{"first\r", "\nsec", "ond\n"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(logs.Lines("node"), "|"); got != "first|second" {
		t.Fatal(got)
	}
	_, _ = w.Write([]byte(strings.Repeat("x", maxLine+100) + "\n"))
	if len(logs.Lines("node")[2]) != maxLine {
		t.Fatal("unbounded child log line")
	}
}

func TestPythonBackend(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		t.Skip("Python is not installed")
	}
	check := exec.Command(python, "--version")
	proc.HideWindow(check)
	if check.Run() != nil {
		t.Skip("Python is not available")
	}
	script, err := filepath.Abs("testdata/echo-backend/echo.py")
	if err != nil {
		t.Fatal(err)
	}
	f := newBackendFixture(t, []string{python, "-u", script})
	if got, err := f.call(t, "echo", `[1,2]`); err != nil || string(got) != `[1, 2]` {
		t.Fatalf("call %s %v", got, err)
	}
	waitFor(t, "Python emit and log", func() bool {
		return string(f.state(f.nodes[0].ID).Outputs["echo"].Value) == `"python emitted"` && len(f.k.Logs.Lines(f.nodes[0].ID)) > 0
	})
}

func TestLogRing(t *testing.T) {
	l := &Logs{}
	for i := 0; i < 205; i++ {
		l.Add("node", fmt.Sprint(i))
	}
	lines := l.Lines("node")
	if len(lines) != 200 || lines[0] != "5" || lines[199] != "204" {
		t.Fatal(lines)
	}
	lines[0] = "changed"
	if l.Lines("node")[0] != "5" {
		t.Fatal("mutable log")
	}
	l.Remove("node")
	if len(l.Lines("node")) != 0 {
		t.Fatal("log not removed")
	}
}
