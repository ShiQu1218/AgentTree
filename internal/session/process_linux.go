package session

import (
	"errors"
	"io"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/aymanbagabas/go-pty"
	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/unix"
)

func outputReader(p pty.Pty) (io.ReadCloser, error) {
	terminal := p.(pty.UnixPty)
	if err := terminal.Slave().Close(); err != nil {
		return nil, err
	}
	return terminal.Master(), nil
}
func finishOutput(t *terminal, drained <-chan struct{}) { <-drained; t.closePTY() }

func waitProcess(cmd *pty.Cmd, kill func()) error {
	// Keep the exited leader waitable so its PID/session ID cannot be reused
	// while background jobs are found and stopped, then let exec reap it.
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		break
	}
	kill()
	return cmd.Wait()
}

func startProcess(cmd *pty.Cmd) (func() error, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() error {
		stopped := map[int]*os.Process{}
		var stopTree func(int, int)
		stopTree = func(pid, parent int) {
			if _, ok := stopped[pid]; ok {
				return
			}
			p, err := os.FindProcess(pid)
			if err != nil {
				return
			}
			child, err := process.NewProcess(int32(pid))
			if err != nil {
				p.Release()
				return
			}
			// Recheck membership after obtaining the stable os.Process handle.
			if parent >= 0 {
				ppid, e := child.Ppid()
				if e != nil || int(ppid) != parent {
					p.Release()
					return
				}
			} else if sid, e := unix.Getsid(pid); e != nil || sid != cmd.Process.Pid {
				p.Release()
				return
			}
			if err = p.Signal(syscall.SIGSTOP); err != nil {
				p.Release()
				return
			}
			stopped[pid] = p
			// SIGSTOP delivery is asynchronous; wait before taking the child snapshot.
			for {
				status, e := child.Status()
				if e != nil || slices.Contains(status, process.Stop) || slices.Contains(status, process.Zombie) {
					break
				}
				time.Sleep(time.Millisecond)
			}
			children, _ := child.Children()
			for _, c := range children {
				stopTree(int(c.Pid), pid)
			}
		}
		stopTree(cmd.Process.Pid, -1)
		// Job-control shells put background jobs in other process groups. They
		// still belong to this PTY's session after the leader exits.
		pids, _ := process.Pids()
		for _, pid := range pids {
			if sid, err := unix.Getsid(int(pid)); err == nil && sid == cmd.Process.Pid {
				stopTree(int(pid), -1)
			}
		}
		for _, p := range stopped {
			_ = p.Kill()
			_ = p.Release()
		}
		return nil
	}, nil
}
