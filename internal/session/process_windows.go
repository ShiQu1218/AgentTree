package session

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"unsafe"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/windows"
)

func outputReader(p pty.Pty) (io.ReadCloser, error) {
	// ClosePseudoConsole is asynchronous on Windows 11 24H2. Keep the read end
	// alive after the library closes its copy so the final frame can reach EOF.
	var handle windows.Handle
	process := windows.CurrentProcess()
	if err := windows.DuplicateHandle(process, windows.Handle(p.(pty.ConPty).OutputPipe().Fd()), process, &handle, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), "terminal-output"), nil
}

var releasePseudoConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReleasePseudoConsole")

func finishOutput(t *terminal, drained <-chan struct{}) {
	t.ptyOnce.Do(func() {
		t.markPTYClosed()
		// On 24H2+, let ConPTY flush on natural disconnect before freeing its handle.
		if releasePseudoConsole.Find() == nil {
			result, _, _ := releasePseudoConsole.Call(t.pty.Fd())
			if result == 0 {
				<-drained
			}
		}
		_ = t.pty.Close()
	})
}
func waitProcess(cmd *pty.Cmd, kill func()) error { return cmd.Wait() }

// Suspend before assigning the job so even immediate children belong to it.
func startProcess(cmd *pty.Cmd) (func() error, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limit := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	hidden := exec.Command(cmd.Path)
	proc.HideWindow(hidden)
	cmd.SysProcAttr = hidden.SysProcAttr
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err = cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	fail := func(err error) (func() error, error) {
		cmd.Process.Kill()
		windows.CloseHandle(job)
		cmd.Wait()
		return nil, err
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return fail(err)
	}
	err = windows.AssignProcessToJobObject(job, process)
	windows.CloseHandle(process)
	if err != nil {
		return fail(fmt.Errorf("track terminal process tree: %w", err))
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fail(err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != uint32(cmd.Process.Pid) {
			continue
		}
		thread, e := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if e != nil {
			return fail(e)
		}
		_, e = windows.ResumeThread(thread)
		windows.CloseHandle(thread)
		if e != nil {
			return fail(e)
		}
		return func() error { return windows.CloseHandle(job) }, nil
	}
	return fail(fmt.Errorf("find suspended terminal thread: %w", err))
}
