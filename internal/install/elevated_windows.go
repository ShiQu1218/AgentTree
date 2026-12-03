package install

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"golang.org/x/sys/windows"
)

// elevatedTask is the Task Scheduler task that starts "<installed> run" with the signed-in
// user's full administrator token at sign-in. Its presence is what "elevated mode on" means.
const elevatedTask = "AgentTree"

// The seams below are replaced in tests.
var (
	schtasks = func(args ...string) ([]byte, error) {
		cmd := exec.Command("schtasks.exe", args...)
		proc.HideWindow(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return out, fmt.Errorf("schtasks %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return out, nil
	}
	processElevated = func() bool { return windows.GetCurrentProcessToken().IsElevated() }
	adminAccount    = isAdminAccount
	currentUserSID  = func() (string, error) {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return "", fmt.Errorf("read the signed-in user: %w", err)
		}
		return user.User.Sid.String(), nil
	}
	setRunValue   = func(path string) error { return registerAs(runValue, path) }
	clearRunValue = func() error { return unregisterAs(runValue) }
	// killAllDaemons also ends a daemon that is this helper's parent, e.g. the
	// elevated daemon that launched "agenttree unelevate" from the canvas.
	// It waits until they are gone, so a following "schtasks /Run" is not dropped as a duplicate (IgnoreNew).
	killAllDaemons = func(installed string) {
		for _, p := range daemonProcessesExcept(installed, strings.EqualFold, -1) {
			_ = p.Kill()
		}
		deadline := time.Now().Add(replaceWait)
		for len(daemonProcessesExcept(installed, strings.EqualFold, -1)) > 0 && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
	}
	adminDir        = proc.AdminDir
	removeAll       = os.RemoveAll
	installedExists = func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	}
)

// ElevatedModeEnabled reports whether the elevated sign-in task is registered.
func ElevatedModeEnabled() bool {
	_, err := schtasks("/Query", "/TN", elevatedTask)
	return err == nil
}

// ProcessElevated reports whether this process runs with administrator rights.
func ProcessElevated() bool { return processElevated() }

// ElevationState reports elevated mode for the settings and status surfaces.
func ElevationState() ElevationStatus {
	return ElevationStatus{Supported: adminAccount(), Enabled: ElevatedModeEnabled(), Running: processElevated()}
}

// CanElevate reports whether a UAC prompt would elevate the signed-in user rather than
// switch to another account; only then do the profile, data folder and tools stay the same.
func CanElevate() error {
	if !adminAccount() {
		return ErrNotAdminAccount
	}
	return nil
}

// isAdminAccount: the token is already elevated, or it is the filtered half of an administrator's split token.
func isAdminAccount() bool {
	token := windows.GetCurrentProcessToken()
	if token.IsElevated() {
		return true
	}
	var kind uint32
	var n uint32
	if err := windows.GetTokenInformation(token, windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), uint32(unsafe.Sizeof(kind)), &n); err != nil {
		return false
	}
	const tokenElevationTypeLimited = 3
	return kind == tokenElevationTypeLimited
}

// EnableElevatedMode registers the elevated sign-in task, drops the standard start-at-sign-in
// entry so two daemons never compete, and restarts the daemon elevated. It needs administrator rights.
func EnableElevatedMode() error {
	if !processElevated() {
		return ErrNeedsAdmin
	}
	installed, err := target()
	if err != nil {
		return err
	}
	if !installedExists(installed) {
		return errors.New("AgentTree is not installed yet; run \"agenttree install\" first")
	}
	// The program the UAC prompt approved, not the profile copy another program could have changed.
	self, err := selfExecutable()
	if err != nil {
		return err
	}
	if err := writeElevatedTask(self); err != nil {
		return err
	}
	if err := clearRunValue(); err != nil {
		return err
	}
	endElevatedTask() // a re-enable must end the task's own instance, or IgnoreNew drops the restart
	killAllDaemons(installed)
	return runElevatedTask()
}

// DisableElevatedMode restores the standard start-at-sign-in entry, removes the elevated task
// and ends the elevated daemon. The caller starts the standard daemon, which must not inherit
// administrator rights. It needs administrator rights.
func DisableElevatedMode() error {
	if !processElevated() {
		return ErrNeedsAdmin
	}
	installed, err := target()
	if err != nil {
		return err
	}
	// The Run entry goes back first so a failure below never leaves AgentTree with no way to start.
	if installedExists(installed) {
		if err := setRunValue(installed); err != nil {
			return err
		}
	}
	if ElevatedModeEnabled() {
		if _, err := schtasks("/Delete", "/TN", elevatedTask, "/F"); err != nil {
			return fmt.Errorf("remove the elevated sign-in task: %w", err)
		}
	}
	killAllDaemons(installed)
	leaveAdminCopy(removeAdminCopy())
	return nil
}

// leaveAdminCopy reports a folder that could not be removed without failing the change: it is
// administrator-only, nothing runs it once the task is gone, and the next change removes it.
func leaveAdminCopy(err error) {
	if err != nil {
		log.Printf("elevated mode: %v; it is removed the next time elevated mode changes", err)
	}
}

// elevatedTarget is the copy the elevated task runs. Any program running as the user may start
// the task, so it must only run code such a program cannot change: the copy in the user's
// profile could be replaced, or its whole folder renamed away and recreated, so the task runs
// a copy in an administrator-only folder instead.
func elevatedTarget() (string, error) {
	dir, err := adminDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agenttree.exe"), nil
}

// writeElevatedTask copies src to the administrator-only folder and registers the elevated
// task to run that copy, replacing an earlier task, including one that ran the profile copy.
func writeElevatedTask(src string) error {
	dst, err := elevatedTarget()
	if err != nil {
		return err
	}
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	// Windows will not replace a running program; end the elevated daemon first.
	stop := func() { endElevatedTask(); killAllDaemons(dst) }
	if err := copyFile(src, dst, stop); err != nil {
		return fmt.Errorf("copy AgentTree to %s: %w", filepath.Dir(dst), err)
	}
	file, err := os.CreateTemp("", "agenttree-task-*.xml")
	if err != nil {
		return fmt.Errorf("write the sign-in task: %w", err)
	}
	defer os.Remove(file.Name())
	_, err = file.Write(utf16File(taskXML(dst, sid)))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write the sign-in task: %w", err)
	}
	if _, err := schtasks("/Create", "/TN", elevatedTask, "/XML", file.Name(), "/F"); err != nil {
		return fmt.Errorf("register the elevated sign-in task: %w", err)
	}
	return nil
}

// prepareElevated keeps elevated mode on across an install: the administrator-only copy gets
// the new version, and an install from before that copy existed moves its task to it.
func prepareElevated(exe string) error {
	if !ElevatedModeEnabled() {
		return nil
	}
	if !processElevated() {
		return ErrInstallNeedsAdmin
	}
	return writeElevatedTask(exe)
}

// removeAdminCopy ends the elevated daemon and deletes the administrator-only folder with the
// copy, its bundled ffmpeg and the plugins installed while elevated mode was on.
func removeAdminCopy() error {
	dst, err := elevatedTarget()
	if err != nil {
		return err
	}
	dir := filepath.Dir(dst)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	killAllDaemons(dst)
	if err := removeBinary(dst); err != nil {
		return fmt.Errorf("remove %s: %w", dst, err)
	}
	// A plugin or ffmpeg the daemon started may hold a file for a moment after it ends.
	deadline := time.Now().Add(replaceWait)
	for {
		err := removeAll(dir)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("remove %s: %w", dir, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func runElevatedTask() error {
	if _, err := schtasks("/Run", "/TN", elevatedTask); err != nil {
		return fmt.Errorf("start AgentTree elevated: %w", err)
	}
	return nil
}

// endElevatedTask stops a daemon the elevated task started. A standard user may end a task
// they own, while killing the elevated process itself is refused.
func endElevatedTask() {
	if ElevatedModeEnabled() {
		_, _ = schtasks("/End", "/TN", elevatedTask)
	}
}

// startsElevated reports whether exe is the installed binary or its administrator-only copy
// and elevated mode is on.
func startsElevated(exe string) bool {
	for _, get := range []func() (string, error){target, elevatedTarget} {
		path, err := get()
		if err != nil {
			continue
		}
		if same, _ := sameFile(exe, path); same || strings.EqualFold(filepath.Clean(exe), filepath.Clean(path)) {
			return ElevatedModeEnabled()
		}
	}
	return false
}

// RunAsAdmin starts exe with args through a UAC prompt and waits for it to finish.
func RunAsAdmin(exe string, args ...string) error {
	if err := CanElevate(); err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	params, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return err
	}
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	const seeMaskNoCloseProcess, seeMaskNoAsync, swHide = 0x40, 0x100, 0
	info := shellExecuteInfo{
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		lpDirectory:  dir,
		nShow:        swHide,
	}
	info.cbSize = uint32(unsafe.Sizeof(info))
	if callErr := shellExecute(&info); callErr != nil {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return errors.New("the administrator prompt was declined")
		}
		return fmt.Errorf("ask for administrator rights: %w", callErr)
	}
	if info.hProcess == 0 {
		return errors.New("the administrator step did not start")
	}
	defer windows.CloseHandle(info.hProcess)
	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("the administrator step failed (exit code %d)", code)
	}
	return nil
}

// StartUnelevated starts the standard daemon from an elevated process. Explorer runs as the
// signed-in user without administrator rights, so a program it opens does too; with no
// arguments, the installed binary starts the daemon and opens the canvas.
func StartUnelevated(exe string) error {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), exe)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start AgentTree without administrator rights: %w", err)
	}
	return cmd.Process.Release()
}

// SpawnDetached starts "exe args..." with no console and outside the caller's job, so it
// outlives the daemon that started it, which the elevated-mode change ends.
func SpawnDetached(exe string, args ...string) error {
	flags := uint32(windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP)
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB, HideWindow: true}
	if err := cmd.Start(); err != nil {
		// A job that forbids breakaway refuses the flag; start inside it instead.
		cmd = exec.Command(exe, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start %s: %w", strings.Join(args, " "), err)
		}
	}
	return cmd.Process.Release()
}

type shellExecuteInfo struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       windows.Handle
}

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// shellExecute calls ShellExecuteExW, which shows the UAC prompt; tests replace it.
var shellExecute = func(info *shellExecuteInfo) error {
	if ok, _, err := procShellExecuteExW.Call(uintptr(unsafe.Pointer(info))); ok == 0 {
		return err
	}
	return nil
}

// taskXML describes the elevated sign-in task. It runs in the user's interactive session,
// so screen capture, the tray, the user's profile and their tools all work as usual.
// The defaults it overrides would stop AgentTree after 72 hours or on battery, and run it at low priority.
func taskXML(installed, sid string) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Starts AgentTree with administrator rights at sign-in so remote control reaches elevated windows.</Description>
    <SecurityDescriptor>` + esc(taskSDDL(sid)) + `</SecurityDescriptor>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + esc(sid) + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(sid) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>false</StartWhenAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>4</Priority>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + esc(installed) + `</Command>
      <Arguments>run</Arguments>
      <WorkingDirectory>` + esc(filepath.Dir(installed)) + `</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`
}

// taskSDDL lets the signed-in user read, run and end the task without administrator rights, as
// update, start and stop do, but not change it. The default grants that user read access only.
func taskSDDL(sid string) string {
	return "D:(A;;FA;;;BA)(A;;FA;;;SY)(A;;FRFX;;;" + sid + ")"
}

// utf16File encodes s as UTF-16LE with a byte-order mark, the encoding schtasks /XML expects.
func utf16File(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 2, 2+2*len(units))
	out[0], out[1] = 0xFF, 0xFE
	for _, u := range units {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}
