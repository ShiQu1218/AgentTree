package install

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fakeElevation replaces every external effect of elevated mode and records what ran.
type fakeElevation struct {
	taskExists bool
	elevated   bool
	runValue   string // the start-at-sign-in entry; "" when absent
	calls      []string
	createXML  string
	failCreate bool
}

// selfContent is what the fake running program holds; EnableElevatedMode copies it.
const selfContent = "agenttree self"

func useFakeElevation(t *testing.T, f *fakeElevation) string {
	t.Helper()
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	installed := filepath.Join(local, "AgentTree", "agenttree.exe")
	self := filepath.Join(local, "Downloads", "agenttree.exe")
	if err := os.MkdirAll(filepath.Dir(self), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(self, []byte(selfContent), 0o755); err != nil {
		t.Fatal(err)
	}
	restore := []func(){}
	swap := func(apply, undo func()) { apply(); restore = append(restore, undo) }
	oldSchtasks, oldElevated, oldSID := schtasks, processElevated, currentUserSID
	oldSet, oldClear, oldKill, oldExists, oldStart := setRunValue, clearRunValue, killAllDaemons, installedExists, startProcess
	oldAdd, oldRemove, oldAdminDir, oldSelf := addToShell, removeFromShell, adminDir, selfExecutable
	swap(func() {
		adminDir = func() (string, error) { return filepath.Join(local, "Program Files", "AgentTree"), nil }
		selfExecutable = func() (string, error) { return self, nil }
		schtasks = func(args ...string) ([]byte, error) {
			f.calls = append(f.calls, "schtasks "+strings.Join(args, " "))
			switch args[0] {
			case "/Query", "/End", "/Run":
				if !f.taskExists {
					return nil, errors.New("no task")
				}
			case "/Create":
				if f.failCreate {
					return nil, errors.New("access denied")
				}
				raw, err := os.ReadFile(args[4])
				if err != nil {
					t.Fatalf("read task file: %v", err)
				}
				f.createXML = decodeUTF16(t, raw)
				f.taskExists = true
			case "/Delete":
				f.taskExists = false
			}
			return nil, nil
		}
		processElevated = func() bool { return f.elevated }
		currentUserSID = func() (string, error) { return "S-1-5-21-1-2-3-1001", nil }
		setRunValue = func(p string) error { f.calls = append(f.calls, "run-set"); f.runValue = p; return nil }
		clearRunValue = func() error { f.calls = append(f.calls, "run-clear"); f.runValue = ""; return nil }
		killAllDaemons = func(path string) {
			if strings.Contains(path, "Program Files") {
				f.calls = append(f.calls, "kill-admin")
				return
			}
			f.calls = append(f.calls, "kill")
		}
		installedExists = func(string) bool { return true }
		startProcess = func(string) error { f.calls = append(f.calls, "start-standard"); return nil }
		addToShell = func(string) {}
		removeFromShell = func() {}
	}, func() {
		addToShell, removeFromShell, adminDir, selfExecutable = oldAdd, oldRemove, oldAdminDir, oldSelf
		schtasks, processElevated, currentUserSID = oldSchtasks, oldElevated, oldSID
		setRunValue, clearRunValue, killAllDaemons, installedExists, startProcess = oldSet, oldClear, oldKill, oldExists, oldStart
	})
	t.Cleanup(func() {
		for _, undo := range restore {
			undo()
		}
	})
	return installed
}

func decodeUTF16(t *testing.T, raw []byte) string {
	t.Helper()
	if len(raw) < 2 || raw[0] != 0xFF || raw[1] != 0xFE || len(raw)%2 != 0 {
		t.Fatalf("task file is not UTF-16LE with a BOM")
	}
	units := make([]uint16, 0, len(raw)/2-1)
	for i := 2; i < len(raw); i += 2 {
		units = append(units, uint16(raw[i])|uint16(raw[i+1])<<8)
	}
	return string(utf16.Decode(units))
}

func callsContain(calls []string, want ...string) bool {
	i := 0
	for _, c := range calls {
		if i < len(want) && c == want[i] {
			i++
		}
	}
	return i == len(want)
}

func TestEnableElevatedModeRegistersTaskAndReplacesRunEntry(t *testing.T) {
	f := &fakeElevation{elevated: true, runValue: "set"}
	installed := useFakeElevation(t, f)

	if err := EnableElevatedMode(); err != nil {
		t.Fatal(err)
	}
	if !f.taskExists || f.runValue != "" {
		t.Fatalf("task = %v, run entry = %q", f.taskExists, f.runValue)
	}
	if !callsContain(f.calls, "run-clear", "schtasks /End /TN AgentTree", "kill", "schtasks /Run /TN AgentTree") {
		t.Fatalf("calls out of order: %v", f.calls)
	}
	for _, want := range []string{
		"<UserId>S-1-5-21-1-2-3-1001</UserId>",
		"<RunLevel>HighestAvailable</RunLevel>",
		"<LogonType>InteractiveToken</LogonType>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<Command>" + adminCopy(installed) + "</Command>",
		"<WorkingDirectory>" + filepath.Dir(adminCopy(installed)) + "</WorkingDirectory>",
		"<Arguments>run</Arguments>",
		"<SecurityDescriptor>D:(A;;FA;;;BA)(A;;FA;;;SY)(A;;FRFX;;;S-1-5-21-1-2-3-1001)</SecurityDescriptor>",
	} {
		if !strings.Contains(f.createXML, want) {
			t.Errorf("task XML lacks %s", want)
		}
	}
}

func TestEnableElevatedModeNeedsAdministratorRights(t *testing.T) {
	f := &fakeElevation{runValue: "set"}
	useFakeElevation(t, f)
	if err := EnableElevatedMode(); !errors.Is(err, ErrNeedsAdmin) {
		t.Fatalf("err = %v, want ErrNeedsAdmin", err)
	}
	if len(f.calls) != 0 || f.runValue == "" {
		t.Fatalf("nothing may change without rights: %v", f.calls)
	}
}

func TestEnableElevatedModeKeepsRunEntryWhenTaskFails(t *testing.T) {
	f := &fakeElevation{elevated: true, runValue: "set", failCreate: true}
	useFakeElevation(t, f)
	if err := EnableElevatedMode(); err == nil {
		t.Fatal("expected an error")
	}
	if f.runValue == "" {
		t.Fatal("the standard start-at-sign-in entry must stay when the task was not registered")
	}
}

func TestDisableElevatedModeRestoresRunEntryFirst(t *testing.T) {
	f := &fakeElevation{elevated: true, taskExists: true}
	installed := useFakeElevation(t, f)

	if err := DisableElevatedMode(); err != nil {
		t.Fatal(err)
	}
	if f.taskExists || f.runValue != installed {
		t.Fatalf("task = %v, run entry = %q", f.taskExists, f.runValue)
	}
	if !callsContain(f.calls, "run-set", "schtasks /Delete /TN AgentTree /F", "kill") {
		t.Fatalf("calls out of order: %v", f.calls)
	}
}

func TestDisableElevatedModeNeedsAdministratorRights(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	useFakeElevation(t, f)
	if err := DisableElevatedMode(); !errors.Is(err, ErrNeedsAdmin) {
		t.Fatalf("err = %v, want ErrNeedsAdmin", err)
	}
	if !f.taskExists {
		t.Fatal("the task must stay without rights")
	}
}

func TestStartDetachedUsesElevatedTaskForInstalledBinary(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)

	if err := StartDetached(installed); err != nil {
		t.Fatal(err)
	}
	if !callsContain(f.calls, "schtasks /Run /TN AgentTree") || callsContain(f.calls, "start-standard") {
		t.Fatalf("installed binary must start through the task: %v", f.calls)
	}

	f.calls = nil
	if err := StartDetached(`C:\Downloads\agenttree.exe`); err != nil {
		t.Fatal(err)
	}
	if !callsContain(f.calls, "start-standard") || callsContain(f.calls, "schtasks /Run /TN AgentTree") {
		t.Fatalf("another copy must start as a plain process: %v", f.calls)
	}
}

func TestStartDetachedStandardModeStartsProcess(t *testing.T) {
	f := &fakeElevation{}
	installed := useFakeElevation(t, f)
	if err := StartDetached(installed); err != nil {
		t.Fatal(err)
	}
	if !callsContain(f.calls, "start-standard") {
		t.Fatalf("calls = %v", f.calls)
	}
}

func TestRegisterPreservesElevatedMode(t *testing.T) {
	f := &fakeElevation{taskExists: true, runValue: "stale"}
	installed := useFakeElevation(t, f)

	if err := register(installed); err != nil {
		t.Fatal(err)
	}
	if f.runValue != "" || !f.taskExists {
		t.Fatalf("upgrade must keep elevated mode: task = %v, run entry = %q", f.taskExists, f.runValue)
	}
	if !callsContain(f.calls, "run-clear", "schtasks /Run /TN AgentTree") {
		t.Fatalf("calls = %v", f.calls)
	}
}

func TestStopRunningEndsElevatedTask(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)
	stopRunning(installed)
	if !callsContain(f.calls, "schtasks /End /TN AgentTree") {
		t.Fatalf("calls = %v", f.calls)
	}
}

func TestUnregisterRemovesElevatedTask(t *testing.T) {
	f := &fakeElevation{taskExists: true, runValue: "set"}
	useFakeElevation(t, f)
	if err := unregister(); err != nil {
		t.Fatal(err)
	}
	if f.taskExists || f.runValue != "" {
		t.Fatalf("task = %v, run entry = %q", f.taskExists, f.runValue)
	}
	if !callsContain(f.calls, "schtasks /End /TN AgentTree", "schtasks /Delete /TN AgentTree /F") {
		t.Fatalf("calls = %v", f.calls)
	}
}

func TestTaskXMLEscapesPaths(t *testing.T) {
	got := taskXML(`C:\Users\A&B\AppData\Local\AgentTree\agenttree.exe`, "S-1-5-21-9")
	if !strings.Contains(got, `<Command>C:\Users\A&amp;B\AppData\Local\AgentTree\agenttree.exe</Command>`) {
		t.Fatalf("command not escaped:\n%s", got)
	}
	if !strings.Contains(got, `<WorkingDirectory>C:\Users\A&amp;B\AppData\Local\AgentTree</WorkingDirectory>`) {
		t.Fatalf("working directory not escaped:\n%s", got)
	}
}

func TestTaskXMLGrantsUserRunAndEndOnly(t *testing.T) {
	got := taskXML(`C:\AgentTree\agenttree.exe`, "S-1-5-21-9<&>")
	want := "<SecurityDescriptor>D:(A;;FA;;;BA)(A;;FA;;;SY)(A;;FRFX;;;S-1-5-21-9&lt;&amp;&gt;)</SecurityDescriptor>"
	if !strings.Contains(got, want) {
		t.Fatalf("security descriptor missing or not escaped:\n%s", got)
	}
}

// adminCopy is where the fake places the administrator-only copy for an installed path.
func adminCopy(installed string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(installed)), "Program Files", "AgentTree", "agenttree.exe")
}

func TestEnableElevatedModeCopiesRunningProgramToAdminFolder(t *testing.T) {
	f := &fakeElevation{elevated: true, runValue: "set"}
	installed := useFakeElevation(t, f)

	if err := EnableElevatedMode(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(adminCopy(installed)); err != nil || string(raw) != selfContent {
		t.Fatalf("admin copy = %q, %v", raw, err)
	}
	if strings.Contains(f.createXML, "<Command>"+installed+"</Command>") {
		t.Fatal("the task must never run the copy in the user's profile")
	}
}

func TestDisableElevatedModeRemovesAdminFolder(t *testing.T) {
	f := &fakeElevation{elevated: true, taskExists: true}
	installed := useFakeElevation(t, f)
	admin := filepath.Dir(adminCopy(installed))
	if err := os.MkdirAll(filepath.Join(admin, "plugins", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adminCopy(installed), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := DisableElevatedMode(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(admin); !os.IsNotExist(err) {
		t.Fatalf("admin folder still there: %v", err)
	}
	if !callsContain(f.calls, "schtasks /Delete /TN AgentTree /F", "kill-admin") {
		t.Fatalf("the elevated daemon must end before its folder goes: %v", f.calls)
	}
}

func TestUnregisterRemovesAdminFolder(t *testing.T) {
	f := &fakeElevation{elevated: true, taskExists: true, runValue: "set"}
	installed := useFakeElevation(t, f)
	if err := os.MkdirAll(filepath.Dir(adminCopy(installed)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unregister(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(adminCopy(installed))); !os.IsNotExist(err) {
		t.Fatalf("admin folder still there: %v", err)
	}
}

// An install from before the administrator-only copy existed runs the profile copy; the next
// install or update moves the task to the administrator-only copy.
func TestInstallInElevatedModeRefreshesAdminCopyAndMovesTask(t *testing.T) {
	f := &fakeElevation{elevated: true, taskExists: true}
	installed := useFakeElevation(t, f)
	exe := filepath.Join(t.TempDir(), "agenttree.exe")
	if err := os.WriteFile(exe, []byte("new version"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Install(exe); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(adminCopy(installed)); err != nil || string(raw) != "new version" {
		t.Fatalf("admin copy = %q, %v", raw, err)
	}
	if !strings.Contains(f.createXML, "<Command>"+adminCopy(installed)+"</Command>") {
		t.Fatalf("task was not moved to the admin copy: %s", f.createXML)
	}
	if !f.taskExists || f.runValue != "" || !callsContain(f.calls, "schtasks /Run /TN AgentTree") {
		t.Fatalf("install must keep elevated mode: task = %v, run entry = %q, calls = %v", f.taskExists, f.runValue, f.calls)
	}
}

func TestInstallInElevatedModeNeedsAdministratorRights(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)
	exe := filepath.Join(t.TempDir(), "agenttree.exe")
	if err := os.WriteFile(exe, []byte("new version"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Install(exe); !errors.Is(err, ErrInstallNeedsAdmin) {
		t.Fatalf("err = %v, want ErrInstallNeedsAdmin", err)
	}
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Fatalf("nothing may be installed without rights: %v", err)
	}
}

func TestStartDetachedUsesElevatedTaskForAdminCopy(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)
	if err := StartDetached(adminCopy(installed)); err != nil {
		t.Fatal(err)
	}
	if !callsContain(f.calls, "schtasks /Run /TN AgentTree") || callsContain(f.calls, "start-standard") {
		t.Fatalf("calls = %v", f.calls)
	}
}

// A plugin or ffmpeg still holding a file must not leave the user with elevated mode half off
// and no daemon: the leftover folder is administrator-only and removed on a later change.
func TestDisableElevatedModeSucceedsWhenAdminFolderStaysBehind(t *testing.T) {
	f := &fakeElevation{elevated: true, taskExists: true}
	installed := useFakeElevation(t, f)
	if err := os.MkdirAll(filepath.Dir(adminCopy(installed)), 0o755); err != nil {
		t.Fatal(err)
	}
	oldRemove, oldWait := removeAll, replaceWait
	removeAll = func(string) error { return errors.New("file in use") }
	replaceWait = 200 * time.Millisecond
	t.Cleanup(func() { removeAll, replaceWait = oldRemove, oldWait })

	if err := DisableElevatedMode(); err != nil {
		t.Fatal(err)
	}
	if f.taskExists || f.runValue != installed {
		t.Fatalf("task = %v, run entry = %q", f.taskExists, f.runValue)
	}
	f.taskExists, f.runValue = true, "set"
	if err := unregister(); err != nil {
		t.Fatal(err)
	}
	if f.taskExists || f.runValue != "" {
		t.Fatalf("uninstall must finish its cleanup: task = %v, run entry = %q", f.taskExists, f.runValue)
	}
}

// useRemoveAll replaces the folder removal with fail, which receives the attempt number from 1,
// and shortens the retry window to wait.
func useRemoveAll(t *testing.T, wait time.Duration, fail func(attempt int) error) *int {
	t.Helper()
	attempts := 0
	oldRemove, oldWait := removeAll, replaceWait
	removeAll = func(dir string) error {
		attempts++
		if err := fail(attempts); err != nil {
			return err
		}
		return os.RemoveAll(dir)
	}
	replaceWait = wait
	t.Cleanup(func() { removeAll, replaceWait = oldRemove, oldWait })
	return &attempts
}

// A plugin or ffmpeg the daemon started lets go of its file a moment later; the removal waits for it.
func TestRemoveAdminCopyRetriesUntilFolderIsFree(t *testing.T) {
	f := &fakeElevation{elevated: true}
	installed := useFakeElevation(t, f)
	admin := filepath.Dir(adminCopy(installed))
	if err := os.MkdirAll(filepath.Join(admin, "plugins", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adminCopy(installed), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	attempts := useRemoveAll(t, 5*time.Second, func(n int) error {
		if !callsContain(f.calls, "kill-admin") {
			t.Error("the folder was removed before the elevated daemon ended")
		}
		if n < 3 {
			return errors.New("file in use")
		}
		return nil
	})

	if err := removeAdminCopy(); err != nil {
		t.Fatal(err)
	}
	if *attempts != 3 {
		t.Fatalf("attempts = %d, want 3", *attempts)
	}
	if _, err := os.Stat(admin); !os.IsNotExist(err) {
		t.Fatalf("admin folder still there: %v", err)
	}
}

func TestRemoveAdminCopyGivesUpAfterTheWait(t *testing.T) {
	f := &fakeElevation{elevated: true}
	installed := useFakeElevation(t, f)
	admin := filepath.Dir(adminCopy(installed))
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	inUse := errors.New("file in use")
	const wait = 300 * time.Millisecond
	attempts := useRemoveAll(t, wait, func(int) error { return inUse })

	start := time.Now()
	err := removeAdminCopy()
	elapsed := time.Since(start)

	if !errors.Is(err, inUse) || !strings.Contains(err.Error(), admin) {
		t.Fatalf("err = %v, want the in-use error naming %s", err, admin)
	}
	if *attempts < 2 || elapsed < wait {
		t.Fatalf("gave up after %d attempts in %v, want retries for %v", *attempts, elapsed, wait)
	}
}

func TestRemoveAdminCopyWithoutFolderDoesNothing(t *testing.T) {
	f := &fakeElevation{elevated: true}
	useFakeElevation(t, f)
	attempts := useRemoveAll(t, time.Second, func(int) error { return nil })

	if err := removeAdminCopy(); err != nil {
		t.Fatal(err)
	}
	if *attempts != 0 || len(f.calls) != 0 {
		t.Fatalf("nothing to remove, but attempts = %d, calls = %v", *attempts, f.calls)
	}
}

// Windows paths are case-insensitive: a path spelled in another case is still the installed
// binary or its administrator-only copy, and starts through the elevated task.
func TestStartsElevatedMatchesPathsIgnoringCase(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)
	other := filepath.Join(filepath.Dir(filepath.Dir(installed)), "Downloads", "agenttree.exe")

	for _, exe := range []string{strings.ToUpper(installed), strings.ToLower(adminCopy(installed))} {
		if !startsElevated(exe) {
			t.Errorf("startsElevated(%s) = false, want true", exe)
		}
	}
	if startsElevated(other) {
		t.Errorf("startsElevated(%s) = true for a program that is neither copy", other)
	}
	f.taskExists = false
	if startsElevated(installed) {
		t.Error("startsElevated = true with elevated mode off")
	}
}

// An 8.3 short name spells the installed binary differently, but it is the same file.
func TestStartsElevatedMatchesShortPathName(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	short := shortPathName(t, installed)

	if !startsElevated(short) {
		t.Fatalf("startsElevated(%s) = false for the installed binary's short name", short)
	}
}

// A path through a directory junction, such as a redirected profile folder, spells the
// installed binary differently, but it is the same file.
func TestStartsElevatedMatchesPathThroughJunction(t *testing.T) {
	f := &fakeElevation{taskExists: true}
	installed := useFakeElevation(t, f)
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	cmd := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	if out, err := exec.Command(cmd, "/c", "mklink", "/J", alias, filepath.Dir(installed)).CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(alias) })

	if !startsElevated(filepath.Join(alias, "agenttree.exe")) {
		t.Fatal("startsElevated = false for the installed binary reached through a junction")
	}
}

func shortPathName(t *testing.T, long string) string {
	t.Helper()
	in, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768) // the longest path Windows returns
	n, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(short, long) {
		t.Skip("8.3 short names are disabled on this volume")
	}
	return short
}

func TestRunAsAdminRefusesAStandardAccount(t *testing.T) {
	old := adminAccount
	adminAccount = func() bool { return false }
	t.Cleanup(func() { adminAccount = old })

	if err := RunAsAdmin(filepath.Join(t.TempDir(), "agenttree.exe"), "elevate"); !errors.Is(err, ErrNotAdminAccount) {
		t.Fatalf("err = %v, want ErrNotAdminAccount before any UAC prompt", err)
	}
}

// spawnHelperEnv makes this test binary, started by SpawnDetached, create the file named by
// its last argument instead of running tests.
const spawnHelperEnv = "AGENTTREE_SPAWN_HELPER"

func TestSpawnDetachedHelper(t *testing.T) {
	if os.Getenv(spawnHelperEnv) == "" {
		t.Skip("run only as SpawnDetached's child")
	}
	if err := os.WriteFile(os.Args[len(os.Args)-1], nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnDetachedStartsTheProgram(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv(spawnHelperEnv, "1")

	if err := SpawnDetached(os.Args[0], "-test.run=^TestSpawnDetachedHelper$", "--", marker); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the detached program did not run")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSpawnDetachedReportsAMissingProgram(t *testing.T) {
	err := SpawnDetached(filepath.Join(t.TempDir(), "missing.exe"), "run")
	if err == nil || !strings.Contains(err.Error(), "start run") {
		t.Fatalf("err = %v, want a start error naming the arguments", err)
	}
}

// fakeShellExecute stands in for ShellExecuteExW so no UAC prompt appears. It records the
// request and answers with err, or with a handle to a real process that exits with exitCode.
func fakeShellExecute(t *testing.T, err error, exitCode int) *shellExecuteInfo {
	t.Helper()
	oldShell, oldAdmin := shellExecute, adminAccount
	adminAccount = func() bool { return true }
	t.Cleanup(func() { shellExecute, adminAccount = oldShell, oldAdmin })
	seen := &shellExecuteInfo{}
	shellExecute = func(info *shellExecuteInfo) error {
		*seen = *info
		if err != nil {
			return err
		}
		child := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "exit "+strconv.Itoa(exitCode))
		if startErr := child.Start(); startErr != nil {
			t.Fatal(startErr)
		}
		t.Cleanup(func() { _ = child.Wait() })
		h, openErr := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(child.Process.Pid))
		if openErr != nil {
			t.Fatal(openErr)
		}
		info.hProcess = h
		return nil
	}
	return seen
}

func TestRunAsAdminAsksForTheRunasVerbWithQuotedArguments(t *testing.T) {
	seen := fakeShellExecute(t, nil, 0)
	exe := filepath.Join(t.TempDir(), "Agent Tree", "agenttree.exe")

	if err := RunAsAdmin(exe, "elevate", "a b"); err != nil {
		t.Fatal(err)
	}
	if got := windows.UTF16PtrToString(seen.lpVerb); got != "runas" {
		t.Errorf("verb = %q, want runas", got)
	}
	if got := windows.UTF16PtrToString(seen.lpFile); got != exe {
		t.Errorf("file = %q, want %q", got, exe)
	}
	if got := windows.UTF16PtrToString(seen.lpParameters); got != `elevate "a b"` {
		t.Errorf("parameters = %q, want the arguments quoted for the command line", got)
	}
	if got := windows.UTF16PtrToString(seen.lpDirectory); got != filepath.Dir(exe) {
		t.Errorf("directory = %q, want %q", got, filepath.Dir(exe))
	}
	if seen.fMask&0x40 == 0 {
		t.Error("SEE_MASK_NOCLOSEPROCESS is not set, so there is no process to wait for")
	}
	if seen.cbSize != uint32(unsafe.Sizeof(shellExecuteInfo{})) {
		t.Errorf("cbSize = %d, want the size of the structure", seen.cbSize)
	}
}

func TestRunAsAdminReportsADeclinedPrompt(t *testing.T) {
	fakeShellExecute(t, windows.ERROR_CANCELLED, 0)

	if err := RunAsAdmin(`C:\agenttree.exe`, "elevate"); err == nil || err.Error() != "the administrator prompt was declined" {
		t.Fatalf("err = %v, want the prompt reported as declined", err)
	}
}

func TestRunAsAdminWrapsOtherShellErrors(t *testing.T) {
	fakeShellExecute(t, windows.ERROR_FILE_NOT_FOUND, 0)

	err := RunAsAdmin(`C:\missing.exe`, "elevate")
	if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || !strings.Contains(err.Error(), "ask for administrator rights") {
		t.Fatalf("err = %v, want the shell error wrapped", err)
	}
}

func TestRunAsAdminWithoutAProcessFails(t *testing.T) {
	old, oldAdmin := shellExecute, adminAccount
	adminAccount = func() bool { return true }
	shellExecute = func(*shellExecuteInfo) error { return nil }
	t.Cleanup(func() { shellExecute, adminAccount = old, oldAdmin })

	if err := RunAsAdmin(`C:\agenttree.exe`, "elevate"); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("err = %v, want a missing process reported", err)
	}
}

func TestRunAsAdminWaitsForTheExitCode(t *testing.T) {
	for _, tc := range []struct {
		code int
		want string
	}{{0, ""}, {3, "exit code 3"}} {
		fakeShellExecute(t, nil, tc.code)
		err := RunAsAdmin(`C:\agenttree.exe`, "elevate")
		if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
			t.Errorf("exit %d: err = %v, want %q", tc.code, err, tc.want)
		}
	}
}
