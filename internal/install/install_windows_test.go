package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestRunKeyRoundTrip(t *testing.T) {
	if os.Getenv("AGENTTREE_TEST_AUTOSTART") != "1" {
		t.Skip("set AGENTTREE_TEST_AUTOSTART=1 to test the real start-at-sign-in registry")
	}
	const name = "AgentTreeTestValue"
	path := `C:\Users\someone\AppData\Local\AgentTree\agenttree.exe`
	t.Cleanup(func() { _ = unregisterAs(name) })
	if err := registerAs(name, path); err != nil {
		t.Fatal(err)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	got, _, err := key.GetStringValue(name)
	if err != nil || got != `"`+path+`" start` {
		t.Fatalf("value = %q, err = %v", got, err)
	}
	if err := unregisterAs(name); err != nil {
		t.Fatal(err)
	}
	if _, _, err := key.GetStringValue(name); err != registry.ErrNotExist {
		t.Fatalf("value still present: %v", err)
	}
	if err := unregisterAs(name); err != nil {
		t.Fatalf("removing a missing value must not fail: %v", err)
	}
}

func TestAddAndRemovePathEntry(t *testing.T) {
	dir := `C:\Users\someone\AppData\Local\AgentTree`
	next, changed := addPathEntry("", dir)
	if !changed || next != dir {
		t.Fatalf("add empty: got (%q, %v)", next, changed)
	}
	next, changed = addPathEntry(`C:\Windows\System32;`+dir+`\`, dir)
	if changed {
		t.Fatalf("duplicate path should not change: %q", next)
	}
	next, changed = addPathEntry(`C:\Windows\System32;C:\Go\bin`, dir)
	if !changed || next != `C:\Windows\System32;C:\Go\bin;`+dir {
		t.Fatalf("append: got (%q, %v)", next, changed)
	}
	removed, changed := removePathEntry(next, dir)
	if !changed || removed != `C:\Windows\System32;C:\Go\bin` {
		t.Fatalf("remove: got (%q, %v)", removed, changed)
	}
	_, changed = removePathEntry(`C:\Windows\System32`, dir)
	if changed {
		t.Fatal("removing absent entry reported changed")
	}
}

func TestHelperSleepingProgram(t *testing.T) {
	if os.Getenv("AGENTTREE_INSTALL_SLEEP") != "1" {
		return
	}
	time.Sleep(time.Minute)
}

// startCopy runs a copy of this test binary from path, so Windows locks it like a running program.
func startCopy(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "-test.run=^TestHelperSleepingProgram$")
	cmd.Env = append(os.Environ(), "AGENTTREE_INSTALL_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
}

// In elevated mode "agenttree update" runs the new copy's "install", which repeats itself
// behind UAC, so the update program running from dst is the grandparent, not the parent.
func TestReplaceRenamesRunningAncestorAside(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "agenttree.exe")
	startCopy(t, dst)
	restore := ancestorExecutables
	ancestorExecutables = func() []string { return []string{filepath.Join(t.TempDir(), "agenttree.exe"), dst} }
	t.Cleanup(func() { ancestorExecutables = restore })
	tmp := filepath.Join(dir, "new.tmp")
	if err := os.WriteFile(tmp, []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := replace(tmp, dst); err != nil {
		t.Fatalf("replace a running program: %v", err)
	}
	if raw, err := os.ReadFile(dst); err != nil || string(raw) != "new" {
		t.Fatalf("dst = %q, %v", raw, err)
	}
	if _, err := os.Stat(dst + ".old"); err != nil {
		t.Fatalf("running program was not kept aside: %v", err)
	}
}

func TestReplaceFailsWhileOtherProgramRuns(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "agenttree.exe")
	startCopy(t, dst) // a daemon stopRunning did not find
	restoreWait := replaceWait
	replaceWait = 300 * time.Millisecond
	t.Cleanup(func() { replaceWait = restoreWait })
	tmp := filepath.Join(dir, "new.tmp")
	if err := os.WriteFile(tmp, []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := replace(tmp, dst); err == nil {
		t.Fatal("replace reported success while another program still runs from dst")
	}
	if _, err := os.Stat(dst + ".old"); !os.IsNotExist(err) {
		t.Fatalf("running program was renamed aside: %v", err)
	}
}

func TestRemoveBinaryMovesRunningSelfOutOfInstallFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "AgentTree")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dir, "agenttree.exe")
	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "agenttree-uninstalled-*.exe"))
	// Registered before startCopy, so it runs after the copy is killed and can be deleted.
	t.Cleanup(func() {
		after, _ := filepath.Glob(filepath.Join(os.TempDir(), "agenttree-uninstalled-*.exe"))
		for _, path := range after {
			if !slices.Contains(before, path) {
				_ = os.Remove(path)
			}
		}
	})
	startCopy(t, installed)
	selfExecutable = func() (string, error) { return installed, nil }
	defer func() { selfExecutable = os.Executable }()
	if err := removeBinary(installed); err != nil {
		t.Fatalf("remove the running program: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("install folder remains: %v", err)
	}
	after, _ := filepath.Glob(filepath.Join(os.TempDir(), "agenttree-uninstalled-*.exe"))
	if len(after) != len(before)+1 {
		t.Fatalf("moved program not found: %v", after)
	}
}
