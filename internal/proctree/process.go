// Package proctree owns child processes and their descendants.
package proctree

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

type Spec struct {
	Command        []string
	Dir            string
	Env            []string
	Stdout, Stderr io.Writer
	Stdin          io.Reader
	// KeepTree retains descendants after the launcher exits, until Stop or cancellation.
	KeepTree bool
}

type Process struct {
	pid     int
	done    chan struct{}
	cleaned chan struct{}
	err     error
	stop    func(time.Duration, <-chan struct{}) error
	once    sync.Once
	stopErr error
	stopped chan struct{}
}

func Start(ctx context.Context, s Spec) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(s.Command) == 0 {
		return nil, fmt.Errorf("command must not be empty")
	}
	path, err := proc.LookPath(s.Command[0])
	if err != nil {
		return nil, fmt.Errorf("find program %q: %w", s.Command[0], err)
	}
	cmd := exec.Command(path, s.Command[1:]...)
	cmd.Dir, cmd.Env = s.Dir, append(os.Environ(), s.Env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.Stdin, s.Stdout, s.Stderr
	// A descendant retaining a pipe must not hold Wait open indefinitely.
	if !s.KeepTree {
		cmd.WaitDelay = time.Second
	}
	proc.HideWindow(cmd)
	stop, pid, err := start(cmd, s.KeepTree)
	if err != nil {
		return nil, fmt.Errorf("start %q: %w", s.Command[0], err)
	}
	p := &Process{pid: pid, done: make(chan struct{}), cleaned: make(chan struct{}), stopped: make(chan struct{}), stop: stop}
	go func() { p.err = cmd.Wait(); close(p.done) }()
	go func() {
		defer close(p.cleaned)
		select {
		case <-ctx.Done():
			_ = p.Stop(time.Second)
		case <-p.done:
			if s.KeepTree {
				select {
				case <-ctx.Done():
					_ = p.Stop(time.Second)
				case <-p.stopped:
				}
			} else {
				_ = p.Stop(0)
			}
		}
	}()
	return p, nil
}

func (p *Process) PID() int    { return p.pid }
func (p *Process) Wait() error { <-p.cleaned; return p.err }
func (p *Process) Stop(grace time.Duration) error {
	p.once.Do(func() { p.stopErr = p.stop(grace, p.done); close(p.stopped) })
	<-p.done
	return p.stopErr
}

// waitGrace waits up to grace for done, so an exited process is not waited on.
// A Linux KeepTree guardian outlives its launcher, so done never fires early there.
func waitGrace(grace time.Duration, done <-chan struct{}) {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}
