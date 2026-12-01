package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	proc.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func installRepo(t *testing.T, manifest string, extra ...func(string)) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gitTest(t, dir, "init")
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, dir, "add", ".")
	for _, setup := range extra {
		setup(dir)
	}
	gitTest(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "fixture")
	commit := gitTest(t, dir, "rev-parse", "HEAD")
	bare := filepath.Join(t.TempDir(), "repo.git")
	gitTest(t, dir, "clone", "--bare", dir, bare)
	return "file:///" + filepath.ToSlash(bare), commit
}

func TestInstallRejectsUnsafeTrees(t *testing.T) {
	for _, name := range []string{"oversize", "symlink", "submodule"} {
		t.Run(name, func(t *testing.T) {
			url, _ := installRepo(t, "name: test\nnodes: []\n", func(dir string) {
				switch name {
				case "oversize":
					file, err := os.Create(filepath.Join(dir, "large"))
					if err != nil {
						t.Fatal(err)
					}
					if err := file.Truncate(50<<20 + 1); err != nil {
						t.Fatal(err)
					}
					file.Close()
					gitTest(t, dir, "add", "large")
				case "symlink":
					blob := gitTest(t, dir, "hash-object", "-w", "plugin.yaml")
					gitTest(t, dir, "update-index", "--add", "--cacheinfo", "120000,"+blob+",link")
				case "submodule":
					gitTest(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",nested")
				}
			})
			h := NewHost(resolve.NewRegistry(), t.TempDir(), nil)
			if _, err := h.install(context.Background(), url, "", false, true); err == nil {
				t.Fatal("unsafe tree installed")
			}
			entries, err := os.ReadDir(h.dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("leftovers: %v %v", entries, err)
			}
		})
	}
}

func TestInstallPreviousNameAndRuntimeRollback(t *testing.T) {
	url, _ := installRepo(t, "name: previous\nversion: 1\nnodes: [{type: previous.node, title: Test}]\n")
	h := NewHost(resolve.NewRegistry(), t.TempDir(), nil)
	if _, err := h.install(context.Background(), url, "", false, true); err != nil {
		t.Fatal(err)
	}
	newURL, _ := installRepo(t, "name: previous\nversion: 2\nnodes: [{type: previous.node, title: Test}]\n")
	if _, err := h.install(context.Background(), newURL, "", true, true); err != nil {
		t.Fatal(err)
	}
	h.kinds = map[string]Kind{"backend": failingInstallKind{}}
	if _, err := h.install(context.Background(), url, "", true, true); err == nil {
		t.Fatal("runtime failure ignored")
	}
	m, err := Load(filepath.Join(h.dir, "previous"))
	if err != nil || m.Version != "2" || h.Plugins()[0].Version != "2" {
		t.Fatalf("old version lost: %+v %v", m, err)
	}
	if typ, ok := h.registry.Type("previous.node"); !ok || typ.Title != "Test" {
		t.Fatal("old runtime lost")
	}
}

func TestInstallFetchesPinnedOlderCommit(t *testing.T) {
	var older string
	url, latest := installRepo(t, "name: test\nversion: 1\nnodes: []\n", func(dir string) {
		gitTest(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "original")
		older = gitTest(t, dir, "rev-parse", "HEAD")
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("name: test\nversion: 2\nnodes: []\n"), 0600); err != nil {
			t.Fatal(err)
		}
		gitTest(t, dir, "add", "plugin.yaml")
	})
	if older == latest {
		t.Fatal("fixture needs two commits")
	}
	h := NewHost(resolve.NewRegistry(), t.TempDir(), nil)
	info, err := h.install(context.Background(), url, older, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "1" || info.Source.Commit != older {
		t.Fatalf("installed wrong commit: %+v", info)
	}
}

type failingInstallKind struct{}

func (failingInstallKind) Runtime(Manifest, NodeSpec, string) (resolve.Runtime, error) {
	return nil, fmt.Errorf("runtime failed")
}

func TestInstallLifecycle(t *testing.T) {
	url, commit := installRepo(t, "name: test\nversion: 1\nnodes: [{type: test.node, title: Test}]\n")
	h := NewHost(resolve.NewRegistry(), t.TempDir(), nil)
	info, err := h.install(context.Background(), url, commit, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "test" || info.Source == nil || info.Source.Commit != commit || info.Source.URL != url {
		t.Fatalf("info = %+v", info)
	}
	if _, err := h.install(context.Background(), url, commit, false, true); err == nil {
		t.Fatal("name clash accepted")
	}
	bad, _ := installRepo(t, "name: test\nunknown: true\n")
	if _, err := h.install(context.Background(), bad, "", true, true); err == nil {
		t.Fatal("invalid manifest accepted")
	}
	if h.Plugins()[0].Version != "1" {
		t.Fatal("failed install replaced old plugin")
	}
	entries, err := os.ReadDir(h.dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "test" {
		t.Fatalf("leftovers: %v %v", entries, err)
	}
	newer, pinned := installRepo(t, "name: test\nversion: 2\nnodes: [{type: test.new, title: New}]\n")
	if _, err := h.install(context.Background(), newer, pinned, true, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.registry.Type("test.node"); ok {
		t.Fatal("old type survived update")
	}
	restarted := NewHost(resolve.NewRegistry(), filepath.Dir(h.dir), nil)
	if errs := restarted.LoadAll(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if restarted.Plugins()[0].Source.Commit != pinned {
		t.Fatal("source did not survive restart")
	}
	if err := h.Uninstall("test"); err != nil {
		t.Fatal(err)
	}
	if len(h.Plugins()) != 0 {
		t.Fatal("uninstall kept inventory")
	}
	if _, ok := h.registry.Type("test.new"); ok {
		t.Fatal("uninstall kept type")
	}
	if err := h.Uninstall("../outside"); err == nil {
		t.Fatal("unsafe uninstall accepted")
	}
}

func TestInstallValidation(t *testing.T) {
	h := NewHost(resolve.NewRegistry(), t.TempDir(), nil)
	for _, url := range []string{"-https://example.com/x", "http://example.com/x", "file:///tmp/x", "https://user:pass@example.com/x", "https://example.com/a b", "https://example.com/a\n", "https:///x", "https://example.com/x#secret"} {
		t.Run(url, func(t *testing.T) {
			if _, err := h.Install(context.Background(), url, ""); err == nil {
				t.Fatal("bad URL accepted")
			}
		})
	}
	for _, commit := range []string{"--upload-pack=bad", "main", "HEAD~1", "abcd\n"} {
		if _, err := h.Install(context.Background(), "https://example.com/x", commit); err == nil {
			t.Fatal("unsafe commit accepted")
		}
	}
	t.Setenv("PATH", "")
	savedPath := proc.SavedPath
	proc.SavedPath = func() []string { return nil }
	t.Cleanup(func() { proc.SavedPath = savedPath })
	if _, err := h.Install(context.Background(), "https://example.com/x", ""); err == nil || !strings.Contains(err.Error(), "Install git to add plugins:") {
		t.Fatalf("missing git: %v", err)
	}
}

func TestInstallTree(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "large"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(50<<20 + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := validateTree(dir); err == nil {
		t.Fatal("oversize accepted")
	}
	os.Remove(filepath.Join(dir, "large"))
	if err := os.Symlink("plugin.yaml", filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink privilege unavailable: %v", err)
	}
	if err := validateTree(dir); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestInstallCancellationBoundsTransportPipeWait(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	h := NewHost(resolve.NewRegistry(), t.TempDir(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.Install(ctx, "https://"+listener.Addr().String()+"/plugin.git", "")
		done <- err
	}()
	select {
	case conn := <-accepted:
		defer conn.Close() // leave TLS negotiation blocked until cancellation returns
	case err := <-done:
		t.Fatalf("git did not reach the test server: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("git did not connect")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Fatalf("cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("git transport pipe blocked cancellation")
	}
	entries, err := os.ReadDir(h.dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("canceled install left folders: %v %v", entries, err)
	}
}

func TestUpdateAndUninstallStopRunningBackend(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "echo-backend")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	build := exec.Command("go", "build", "-o", exe, "./testdata/echo-backend")
	proc.HideWindow(build)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	f := newBackendFixture(t, []string{exe})
	pid := func() int {
		var out struct{ PID int }
		_ = json.Unmarshal(f.state(f.nodes[0].ID).Outputs["echo"].Value, &out)
		return out.PID
	}
	firstPID := pid()
	old := f.k.plugins[f.dir]
	commandJSON, _ := json.Marshal([]string{exe})
	url, _ := installRepo(t, fmt.Sprintf("name: echo\nversion: 2\nbackend:\n  command: %s\nnodes:\n  - type: echo.node\n    title: Echo\n    outputs: [{name: echo, type: status}]\n  - type: echo.other\n    title: Other\n    outputs: [{name: echo, type: status}]\n", commandJSON))
	// The running backend has the plugin folder as its working directory.
	if _, err := f.host.install(context.Background(), url, "", true, true); err != nil {
		t.Fatalf("update with a running backend: %v", err)
	}
	if old.ctx.Err() == nil {
		t.Fatal("update left the previous backend running")
	}
	waitFor(t, "restarted backend", func() bool { return pid() != 0 && pid() != firstPID })
	running := f.k.plugins[f.dir]
	if err := f.host.Uninstall("echo"); err != nil {
		t.Fatalf("uninstall with a running backend: %v", err)
	}
	if running.ctx.Err() == nil || f.k.plugins[f.dir] != nil {
		t.Fatal("uninstall left the backend running")
	}
	if _, err := os.Stat(f.dir); !os.IsNotExist(err) {
		t.Fatalf("plugin folder remains: %v", err)
	}
}

func TestInstallUpdateAndUninstallStopBackend(t *testing.T) {
	manifest := "name: test\nversion: %d\nbackend:\n  command: [\"node\", \"index.js\"]\nnodes: [{type: test.node, title: Test}]\n"
	url, _ := installRepo(t, fmt.Sprintf(manifest, 1))
	backends := NewBackends(context.Background(), nil)
	h := NewHost(resolve.NewRegistry(), t.TempDir(), map[string]Kind{"backend": backends})
	if _, err := h.install(context.Background(), url, "", false, true); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.dir, "test")
	first := backends.plugins[dir]
	if first == nil {
		t.Fatal("backend not created")
	}
	// The same command must still restart, or the old code keeps running from the replaced folder.
	newer, _ := installRepo(t, fmt.Sprintf(manifest, 2))
	if _, err := h.install(context.Background(), newer, "", true, true); err != nil {
		t.Fatal(err)
	}
	second := backends.plugins[dir]
	if second == nil || second == first || first.ctx.Err() == nil {
		t.Fatal("update kept the old backend running")
	}
	if err := h.Uninstall("test"); err != nil {
		t.Fatal(err)
	}
	if backends.plugins[dir] != nil || second.ctx.Err() == nil {
		t.Fatal("uninstall kept the backend running")
	}
}

func TestUpdateKeepsAgentTerminalsAndUninstallStopsThem(t *testing.T) {
	manifest := "name: test\nversion: %d\nnodes: [{type: test.agent, title: Agent, pty: {command: agent}}]\n"
	url, _ := installRepo(t, fmt.Sprintf(manifest, 1))
	ptys := NewPTYs(nil, nil, "self")
	h := NewHost(resolve.NewRegistry(), t.TempDir(), map[string]Kind{"pty": ptys})
	if _, err := h.install(context.Background(), url, "", false, true); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(h.dir, "test") + "/test.agent"
	first := ptys.runtimes[key]
	if first == nil {
		t.Fatal("pty runtime not created")
	}
	// A user's running agent session must survive a plugin update.
	newer, _ := installRepo(t, fmt.Sprintf(manifest, 2))
	if _, err := h.install(context.Background(), newer, "", true, true); err != nil {
		t.Fatal(err)
	}
	second := ptys.runtimes[key]
	if second == nil || second.ptyState != first.ptyState || first.closed {
		t.Fatal("update closed the agent terminals")
	}
	if err := h.Uninstall("test"); err != nil {
		t.Fatal(err)
	}
	if ptys.runtimes[key] != nil || !second.closed {
		t.Fatal("uninstall kept the agent terminals")
	}
}

func TestUninstallMissingPluginLeavesNoEntry(t *testing.T) {
	h := NewHost(resolve.NewRegistry(), t.TempDir(), map[string]Kind{"backend": NewBackends(context.Background(), nil)})
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A second click on Uninstall must not bring the plugin back as a broken entry.
	if err := h.Uninstall("gone"); err == nil {
		t.Fatal("uninstalling a missing plugin succeeded")
	}
	if got := h.Plugins(); len(got) != 0 {
		t.Fatalf("phantom plugin listed: %+v", got)
	}
}
