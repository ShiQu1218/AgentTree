package proctree

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

const guardianArg = "--agenttree-process-guardian"

// A parent-death signal alone kills only the direct child. The guardian owns
// the entire process group and kills it when the daemon's control pipe closes.
func init() {
	if len(os.Args) < 3 || os.Args[1] != guardianArg || os.Getenv("AGENTTREE_PROCESS_GUARDIAN") != "1" {
		return
	}
	runtime.LockOSThread()
	_ = os.Unsetenv("AGENTTREE_PROCESS_GUARDIAN")
	keepTree := os.Getenv("AGENTTREE_PROCESS_KEEP_TREE") == "1"
	_ = os.Unsetenv("AGENTTREE_PROCESS_KEEP_TREE")
	control := os.NewFile(3, "control")
	ready := os.NewFile(4, "ready")
	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.Env = os.Environ()
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		_ = json.NewEncoder(ready).Encode(guardianReady{Error: err.Error()})
		os.Exit(1)
	}
	group := -cmd.Process.Pid
	_ = json.NewEncoder(ready).Encode(guardianReady{PID: cmd.Process.Pid})
	_ = ready.Close()
	controlClosed := make(chan struct{})
	go func() {
		defer close(controlClosed)
		var command [1]byte
		for {
			_, err := control.Read(command[:])
			if err != nil {
				_ = syscall.Kill(group, syscall.SIGKILL)
				return
			}
			_ = syscall.Kill(group, syscall.SIGTERM)
		}
	}()
	if keepTree {
		// Keep the launcher unreaped so its process group ID cannot be reused.
		<-controlClosed
	}
	err := cmd.Wait()
	if !keepTree {
		_ = syscall.Kill(group, syscall.SIGKILL)
	}
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() > 0 {
			os.Exit(exit.ExitCode())
		}
		os.Exit(1)
	}
	os.Exit(0)
}

type guardianReady struct {
	PID   int
	Error string
}

func start(cmd *exec.Cmd, keepTree bool) (func(time.Duration, <-chan struct{}) error, int, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, 0, err
	}
	controlR, controlW, err := os.Pipe()
	if err != nil {
		return nil, 0, err
	}
	defer controlR.Close()
	readyR, readyW, err := os.Pipe()
	if err != nil {
		controlW.Close()
		return nil, 0, err
	}
	defer readyR.Close()
	defer readyW.Close()
	cmd.Args = append([]string{executable, guardianArg, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = executable
	cmd.Env = append(cmd.Env, "AGENTTREE_PROCESS_GUARDIAN=1")
	if keepTree {
		cmd.Env = append(cmd.Env, "AGENTTREE_PROCESS_KEEP_TREE=1")
	}
	cmd.ExtraFiles = []*os.File{controlR, readyW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	if err := cmd.Start(); err != nil {
		controlW.Close()
		return nil, 0, err
	}
	_ = readyW.Close()
	var ready guardianReady
	if err := json.NewDecoder(io.LimitReader(readyR, 64<<10)).Decode(&ready); err != nil || ready.Error != "" {
		_ = controlW.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, 0, fmt.Errorf("start process guardian: %v %s", err, ready.Error)
	}
	return func(grace time.Duration, done <-chan struct{}) error {
		if grace > 0 {
			_, _ = controlW.Write([]byte{1})
			waitGrace(grace, done)
		}
		return controlW.Close()
	}, ready.PID, nil
}
