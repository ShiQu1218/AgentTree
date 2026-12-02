package access

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func TestToolsAndPolicy(t *testing.T) {
	dir := t.TempDir()
	m, err := New(dir, "B")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := m.SetSettings(Settings{Mode: "folders", Folders: []string{root}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hello.txt")
	ctx := context.Background()
	if _, err := m.tool(ctx, "files_write", Args{Path: path, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	value, err := m.tool(ctx, "files_read", Args{Path: path})
	if err != nil || value.(string) != "hello" {
		t.Fatalf("read: %v %v", value, err)
	}
	if _, err := m.tool(ctx, "files_list", Args{Path: root}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.tool(ctx, "files_write", Args{Path: path, Content: "/wAB", Encoding: "base64"}); err != nil {
		t.Fatal(err)
	}
	if value, err := m.tool(ctx, "files_read", Args{Path: path, Encoding: "base64"}); err != nil || value != "/wAB" {
		t.Fatal("binary round trip failed")
	}
	if _, err := m.tool(ctx, "files_read", Args{Path: path}); err == nil {
		t.Fatal("binary read silently replaced invalid UTF-8")
	}
	if _, err := m.tool(ctx, "command_run", Args{Command: "echo hello"}); err == nil {
		t.Fatal("folders allowed commands")
	}
	if _, err := m.tool(ctx, "files_delete", Args{Path: path}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetSettings(Settings{Mode: "off"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"files_list", "files_read", "files_write", "files_delete", "command_run"} {
		if _, err := m.tool(ctx, name, Args{Path: path, Command: "echo hello"}); err == nil {
			t.Errorf("off allowed %s", name)
		}
	}
}

func TestLinksAndLimits(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Log("Symbolic links unavailable; testing a Windows junction instead")
		cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", link, outside)
		proc.HideWindow(cmd)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetSettings(Settings{Mode: "folders", Folders: []string{root}}); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"files_list", "files_read", "files_write", "files_delete"} {
		if _, err := m.tool(context.Background(), name, Args{Path: filepath.Join(link, "secret"), Content: "bad"}); err == nil {
			t.Fatalf("link escape: %s", name)
		}
	}
	data, err := os.ReadFile(secret)
	if err != nil || string(data) != "secret" {
		t.Fatal("outside file changed")
	}
	large := filepath.Join(root, "large")
	f, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(readCap + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := m.tool(context.Background(), "files_read", Args{Path: large}); err == nil {
		t.Fatal("oversize read")
	}
	if _, err := m.tool(context.Background(), "files_write", Args{Path: root, Content: "bad"}); err == nil {
		t.Fatal("replaced folder")
	}
}

func TestWindowsJunctionEscape(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows junctions only")
	}
	root, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(root, "junction")
	cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", link, outside)
	proc.HideWindow(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	s := Settings{Mode: "folders", Folders: []string{root}}
	for _, path := range []string{link, filepath.Join(link, "new", "file")} {
		if r, _, err := rooted(s, path); err == nil {
			r.Close()
			t.Fatal("junction escaped allowed folder")
		}
	}
}

func TestGrantsPersistenceAndSweep(t *testing.T) {
	dir := t.TempDir()
	m, err := New(dir, "B")
	if err != nil {
		t.Fatal(err)
	}
	c := ConsumerRef{Machine: "A", Node: "agent"}
	token, err := m.Grant(c)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := m.Grant(c); err != nil || token != again {
		t.Fatal("grant not idempotent")
	}
	m, err = New(dir, "B")
	if err != nil {
		t.Fatal(err)
	}
	request := func(token string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/v1/local/mcp/"+token, strings.NewReader(`{}`))
		m.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("token check status: %d, want %d", w.Code, want)
		}
	}
	request("", 404)
	request(strings.Repeat("0", 64), 404)
	node := graph.Node{ID: "agent", Inputs: map[string][]graph.Ref{"access": {{Machine: "B", Node: "computer", Port: "access"}}}}
	if err := m.Sweep("A", []graph.Node{node}); err != nil {
		t.Fatal(err)
	}
	if len(m.grants) != 1 {
		t.Fatal("valid grant swept")
	}
	machines := map[string]map[string]graph.Node{}
	e := event.New("snapshot", map[string]any{"nodes": []graph.Node{}, "stale": true})
	e.Machine = "A"
	if err := m.Observe(e, machines); err != nil || len(m.grants) != 1 {
		t.Fatal("stale snapshot revoked grant")
	}
	e = event.New("snapshot", map[string]any{"nodes": []graph.Node{node}})
	e.Machine = "A"
	if err := m.Observe(e, machines); err != nil {
		t.Fatal(err)
	}
	e = event.New("node", map[string]any{"node": graph.Node{ID: "agent"}})
	e.Machine = "A"
	if err := m.Observe(e, machines); err != nil {
		t.Fatal(err)
	}
	request(token, 404)
	m, err = New(dir, "B")
	if err != nil || len(m.grants) != 0 {
		t.Fatal("revocation not persisted")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "access.json"))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("grant permissions")
		}
	}
}

func TestObserveRevokesUnknownConsumers(t *testing.T) {
	dir := t.TempDir()
	m, err := New(dir, "self")
	if err != nil {
		t.Fatal(err)
	}
	for _, machine := range []string{"self", "offline", "unknown"} {
		if _, err := m.Grant(ConsumerRef{Machine: machine, Node: "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	m, err = New(dir, "self")
	if err != nil {
		t.Fatal(err)
	}
	machines := map[string]map[string]graph.Node{}
	if err := m.Observe(event.New("machines", []map[string]string{{"id": "offline", "state": "offline"}}), machines); err != nil {
		t.Fatal(err)
	}
	if len(m.grants) != 2 {
		t.Fatalf("kept grants: %+v", m.grants)
	}
	for _, g := range m.grants {
		if g.Consumer.Machine == "unknown" {
			t.Fatal("unknown consumer retained")
		}
	}
	m, err = New(dir, "self")
	if err != nil || len(m.grants) != 2 {
		t.Fatal("cleanup not persisted", err)
	}
	if err := m.Observe(event.New("machines", []map[string]string{}), machines); err != nil {
		t.Fatal(err)
	}
	if len(m.grants) != 1 || m.grants[0].Consumer.Machine != "self" {
		t.Fatal("removed peer retained or local grant revoked")
	}
}

func TestAccessCommandHelper(t *testing.T) {
	for _, arg := range os.Args {
		switch arg {
		case "access-output":
			os.Stdout.WriteString(strings.Repeat("x", outputCap+1024))
			os.Exit(0)
		case "access-parent":
			cmd := exec.Command(os.Args[0], "-test.run=^TestAccessCommandHelper$", "--", "access-child", os.Args[len(os.Args)-1])
			proc.HideWindow(cmd)
			if err := cmd.Start(); err != nil {
				os.Exit(1)
			}
			time.Sleep(20 * time.Second)
			os.Exit(0)
		case "access-child":
			time.Sleep(3 * time.Second)
			_ = os.WriteFile(os.Args[len(os.Args)-1], []byte("escaped"), 0600)
			os.Exit(0)
		}
	}
}

func TestCommands(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	value, err := m.tool(context.Background(), "command_run", Args{Argv: []string{os.Args[0], "-test.run=^TestAccessCommandHelper$", "--", "access-output"}})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	if len(result["output"].(string)) != outputCap || !result["truncated"].(bool) {
		t.Fatal("output cap")
	}
	if _, err := m.tool(context.Background(), "command_run", Args{Command: "echo shell-line"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range []Args{{}, {Command: "echo", Argv: []string{"echo"}}, {Command: "echo", Timeout: 601}} {
		if _, err := m.tool(context.Background(), "command_run", args); err == nil {
			t.Fatal("invalid command accepted")
		}
	}
	marker := filepath.Join(t.TempDir(), "escaped")
	_, err = m.tool(context.Background(), "command_run", Args{Argv: []string{os.Args[0], "-test.run=^TestAccessCommandHelper$", "--", "access-parent", marker}, Timeout: 1})
	if err == nil {
		t.Fatal("timeout ignored")
	}
	time.Sleep(3200 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("descendant survived timeout")
	}
}

func TestSettingsPreserveIdentity(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"machine":"B","user":7}`), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(dir, "B")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetSettings(Settings{Mode: "off"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if json.Unmarshal(raw, &values) != nil || values["machine"] != "B" || values["allowAccess"] != "off" {
		t.Fatal("identity lost")
	}
}

func TestPathChecks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	settings := Settings{Mode: "folders", Folders: []string{root}}
	for _, path := range []string{filepath.Join(root, "..", "secret"), outside, filepath.Join(outside, "missing", "file")} {
		if r, _, err := rooted(settings, path); err == nil {
			r.Close()
			t.Errorf("allowed %s", path)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Case.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Case.txt")
	if runtime.GOOS == "windows" {
		path = filepath.Join(root, "CASE.TXT")
	}
	r, _, err := rooted(settings, path)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if runtime.GOOS == "windows" {
		for _, bad := range []string{`\\?\C:\file`, `\\.\NUL`, filepath.Join(root, "file:stream"), filepath.Join(root, "CON.txt")} {
			if r, _, err := rooted(settings, bad); err == nil {
				r.Close()
				t.Errorf("allowed %s", bad)
			}
		}
	}
}

func writeAccessSettings(t *testing.T, dir string, s Settings) {
	t.Helper()
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDeletedAllowedFolderDoesNotBlockStartupOrModeChanges(t *testing.T) {
	dir, folder := t.TempDir(), t.TempDir()
	gone := filepath.Join(folder, "gone")
	if err := os.Mkdir(gone, 0700); err != nil {
		t.Fatal(err)
	}
	m, err := New(dir, "A")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetSettings(Settings{Mode: "folders", Folders: []string{gone}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	m, err = New(dir, "A")
	if err != nil {
		t.Fatalf("startup failed with a deleted allowed folder: %v", err)
	}
	if r, _, err := rooted(m.Settings(), filepath.Join(gone, "file")); err == nil {
		r.Close()
		t.Fatal("a missing allowed folder granted access")
	}
	if err := m.SetSettings(Settings{Mode: "off", Folders: m.Settings().Folders}); err != nil {
		t.Fatalf("switching to off failed: %v", err)
	}
	if err := m.SetSettings(Settings{Mode: "folders", Folders: m.Settings().Folders}); err == nil {
		t.Fatal("folders mode accepted a missing folder")
	}
}

func TestLinkedAllowedFolderWorksAfterReload(t *testing.T) {
	dir, parent := t.TempDir(), t.TempDir()
	real := filepath.Join(parent, "real")
	link := filepath.Join(parent, "link")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", link, real)
		proc.HideWindow(cmd)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(real, "file.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	writeAccessSettings(t, dir, Settings{Mode: "folders", Folders: []string{link, link}})
	m, err := New(dir, "A")
	if err != nil {
		t.Fatal(err)
	}
	if folders := m.Settings().Folders; len(folders) != 1 {
		t.Fatalf("folders were not deduplicated: %v", folders)
	}
	r, _, err := rooted(m.Settings(), filepath.Join(link, "file.txt"))
	if err != nil {
		t.Fatalf("linked allowed folder rejected after reload: %v", err)
	}
	r.Close()
}

// An allowed folder reached through a symlink, a junction or an 8.3 short name
// still covers its files: they resolve to the folder's canonical path.
func TestAllowedFolderThroughALink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// Without the symlink privilege, a directory junction is the Windows equivalent.
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, real).CombinedOutput(); err != nil {
			t.Skipf("cannot create a link here: %v %s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(real, "a.txt"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := Settings{Mode: "folders", Folders: []string{link}}
	r, rel, err := rooted(settings, filepath.Join(link, "a.txt"))
	if err != nil {
		t.Fatalf("file in a linked allowed folder refused: %v", err)
	}
	r.Close()
	if rel != "a.txt" {
		t.Fatalf("rel = %q", rel)
	}
	if r, _, err := rooted(settings, filepath.Join(link, "..", "outside.txt")); err == nil {
		r.Close()
		t.Fatal("a path outside the linked folder was allowed")
	}
}
