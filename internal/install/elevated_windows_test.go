package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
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
