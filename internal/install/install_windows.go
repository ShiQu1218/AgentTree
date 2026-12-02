package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue = "AgentTree"
)

// replaceWait is shortened in tests.
var replaceWait = 5 * time.Second

func target() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("LOCALAPPDATA is not set")
	}
	return filepath.Join(base, "AgentTree", "agenttree.exe"), nil
}

func register(path string) error {
	if ElevatedModeEnabled() {
		// The elevated sign-in task starts AgentTree; a Run entry would start a second, standard daemon.
		if err := clearRunValue(); err != nil {
			return err
		}
	} else if err := setRunValue(path); err != nil {
		return err
	}
	addToShell(path)
	return StartDetached(path)
}

// addToShell and removeFromShell put AgentTree on the user's Path and in the Start Menu and
// on the desktop, and take it off again; replaced in tests.
var (
	addToShell = func(path string) {
		_ = ensureUserPath(filepath.Dir(path))
		_ = createShortcuts(path)
	}
	removeFromShell = func() {
		if installed, err := target(); err == nil {
			_ = removeUserPath(filepath.Dir(installed))
		}
		_ = removeShortcuts()
	}
)

func unregister() error {
	if ElevatedModeEnabled() {
		_, _ = schtasks("/End", "/TN", elevatedTask) // the daemon it started must stop before its binary is removed
		if _, err := schtasks("/Delete", "/TN", elevatedTask, "/F"); err != nil {
			return fmt.Errorf("remove the elevated sign-in task (run \"agenttree unelevate\" first): %w", err)
		}
		if err := removeAdminCopy(); err != nil {
			return err
		}
	}
	if err := clearRunValue(); err != nil {
		return err
	}
	removeFromShell()
	return nil
}

const envKey = `Environment`

func ensureUserPath(dir string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	current, valType, err := key.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if valType != registry.EXPAND_SZ && valType != registry.SZ {
		valType = registry.EXPAND_SZ
	}
	next, changed := addPathEntry(current, dir)
	if !changed {
		return nil
	}
	return setUserPath(key, valType, next)
}

func removeUserPath(dir string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	current, valType, err := key.GetStringValue("Path")
	if err != nil {
		return err
	}
	next, changed := removePathEntry(current, dir)
	if !changed {
		return nil
	}
	return setUserPath(key, valType, next)
}

// setUserPath writes Path and tells Explorer, so terminals opened afterwards see it without signing out.
func setUserPath(key registry.Key, valType uint32, next string) error {
	var err error
	if valType == registry.EXPAND_SZ {
		err = key.SetExpandStringValue("Path", next)
	} else {
		err = key.SetStringValue("Path", next)
	}
	if err != nil {
		return err
	}
	param, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return err
	}
	const hwndBroadcast, wmSettingChange, smtoAbortIfHung, timeoutMs = 0xffff, 0x001A, 0x0002, 1000
	procSendMessageTimeoutW.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(param)), smtoAbortIfHung, timeoutMs, 0)
	return nil
}

var procSendMessageTimeoutW = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func addPathEntry(current, dir string) (string, bool) {
	want := filepath.Clean(dir)
	var entries []string
	for _, item := range strings.Split(current, ";") {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if strings.EqualFold(filepath.Clean(trimmed), want) {
			return current, false
		}
		entries = append(entries, trimmed)
	}
	entries = append(entries, want)
	return strings.Join(entries, ";"), true
}

func removePathEntry(current, dir string) (string, bool) {
	want := filepath.Clean(dir)
	var kept []string
	changed := false
	for _, item := range strings.Split(current, ";") {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if strings.EqualFold(filepath.Clean(trimmed), want) {
			changed = true
			continue
		}
		kept = append(kept, trimmed)
	}
	if !changed {
		return current, false
	}
	return strings.Join(kept, ";"), true
}

func shortcutPaths() []string {
	var paths []string
	if appData := os.Getenv("APPDATA"); appData != "" {
		startMenu := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs")
		if info, err := os.Stat(startMenu); err == nil && info.IsDir() {
			paths = append(paths, filepath.Join(startMenu, "AgentTree.lnk"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		desktop := filepath.Join(home, "Desktop")
		if info, err := os.Stat(desktop); err == nil && info.IsDir() {
			paths = append(paths, filepath.Join(desktop, "AgentTree.lnk"))
		}
	}
	return paths
}

func createShortcuts(exe string) error {
	var firstErr error
	for _, lnk := range shortcutPaths() {
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
			`$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:AGENTTREE_LNK); $s.TargetPath = $env:AGENTTREE_EXE; $s.Arguments = 'open'; $s.WorkingDirectory = $env:AGENTTREE_DIR; $s.IconLocation = "$env:AGENTTREE_EXE,0"; $s.WindowStyle = 7; $s.Description = 'AgentTree'; $s.Save()`)
		cmd.Env = append(os.Environ(),
			"AGENTTREE_LNK="+lnk,
			"AGENTTREE_EXE="+exe,
			"AGENTTREE_DIR="+filepath.Dir(exe),
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
		if err := cmd.Run(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func removeShortcuts() error {
	for _, lnk := range shortcutPaths() {
		_ = os.Remove(lnk)
	}
	return nil
}

func registerAs(name, path string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open the start-at-sign-in list: %w", err)
	}
	defer key.Close()
	if err := key.SetStringValue(name, `"`+path+`" start`); err != nil {
		return fmt.Errorf("register start at sign-in: %w", err)
	}
	return nil
}

func unregisterAs(name string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open the start-at-sign-in list: %w", err)
	}
	defer key.Close()
	if err := key.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("remove start at sign-in: %w", err)
	}
	return nil
}

// StartDetached starts "<exe> run" with no console window and returns at once.
// In elevated mode the installed binary starts through its elevated task instead.
func StartDetached(exe string) error {
	if startsElevated(exe) {
		return runElevatedTask()
	}
	return startProcess(exe)
}

// startProcess is replaced in tests.
var startProcess = func(exe string) error {
	cmd := exec.Command(exe, "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start AgentTree: %w", err)
	}
	return cmd.Process.Release()
}

// stopRunning ends the daemons started from the installed binary; Windows will
// not replace or delete a program that is running. Other commands of that binary,
// such as the "agenttree update" waiting for this install, keep running.
func stopRunning(installed string) {
	endElevatedTask()
	paths := []string{installed}
	if admin, err := elevatedTarget(); err == nil {
		paths = append(paths, admin) // refused unless this process is elevated; endElevatedTask covers that
	}
	for _, path := range paths {
		for _, p := range daemonProcesses(path, strings.EqualFold) {
			_ = p.Kill()
		}
	}
	_ = os.Remove(installed + ".old") // left by an earlier replace; still locked while that program runs
}

// replace retries because a process that was just ended holds its file for a moment.
// Only the "agenttree update" that started this install is expected to keep running from dst,
// as its parent or, when the install repeated itself behind UAC, its grandparent; that program
// cannot be replaced but can be renamed aside. Any other holder, such as a daemon that
// stopRunning missed, makes replace fail so install never reports a stale success.
func replace(tmp, dst string) error {
	aside := ancestorRunsFrom(dst)
	deadline := time.Now().Add(replaceWait)
	for {
		err := os.Rename(tmp, dst)
		if err == nil {
			return nil
		}
		if aside {
			old := dst + ".old"
			_ = os.Remove(old)
			if os.Rename(dst, old) == nil {
				if err = os.Rename(tmp, dst); err == nil {
					return nil
				}
				_ = os.Rename(old, dst)
			}
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ancestorExecutables lists the programs of this process's parent and grandparent; replaced in tests.
var ancestorExecutables = func() []string {
	var exes []string
	pid := int32(os.Getppid())
	for range 2 {
		p, err := process.NewProcess(pid)
		if err != nil {
			break
		}
		if exe, err := p.Exe(); err == nil {
			exes = append(exes, exe)
		}
		if pid, err = p.Ppid(); err != nil {
			break
		}
	}
	return exes
}

func ancestorRunsFrom(dst string) bool {
	for _, exe := range ancestorExecutables() {
		if same, _ := sameFile(exe, dst); same {
			return true
		}
	}
	return false
}

// selfExecutable is replaced in tests.
var selfExecutable = os.Executable

func removeBinary(installed string) error {
	if self, err := selfExecutable(); err == nil {
		if same, _ := sameFile(self, installed); same {
			return removeRunningBinary(installed)
		}
	}
	deadline := time.Now().Add(replaceWait)
	for {
		err := os.Remove(installed)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(filepath.Dir(installed)) // only succeeds when empty
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// removeRunningBinary deletes the program this process runs from. Windows refuses to
// delete it while it runs, so move it out of the install folder and let a hidden
// command delete it after this process exits.
func removeRunningBinary(installed string) error {
	name := fmt.Sprintf("agenttree-uninstalled-%d.exe", time.Now().UnixNano())
	moved := filepath.Join(os.TempDir(), name)
	if err := os.Rename(installed, moved); err != nil {
		// %TEMP% may be on another drive; the install folder's parent is on the same one.
		moved = filepath.Join(filepath.Dir(filepath.Dir(installed)), name)
		if err := os.Rename(installed, moved); err != nil {
			return err
		}
	}
	_ = os.Remove(filepath.Dir(installed)) // only succeeds when empty
	cmd := exec.Command("cmd.exe")
	proc.HideWindow(cmd)
	// cmd.exe parses its own command line, so pass it verbatim rather than Go-quoted.
	cmd.SysProcAttr.CmdLine = `cmd.exe /C ping 127.0.0.1 -n 2 >nul & del /F /Q "` + moved + `"`
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP
	if err := cmd.Start(); err != nil {
		return nil // the binary is already out of the install folder; only a temporary file remains
	}
	return cmd.Process.Release()
}
