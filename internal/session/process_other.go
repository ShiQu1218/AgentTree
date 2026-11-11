//go:build !windows && !linux

package session

import (
	"errors"
	"github.com/aymanbagabas/go-pty"
	"io"
)

func outputReader(pty.Pty) (io.ReadCloser, error) {
	return nil, errors.New("Unsupported terminal platform.")
}
func finishOutput(t *terminal, drained <-chan struct{}) { t.closePTY() }
func waitProcess(cmd *pty.Cmd, kill func()) error       { return cmd.Wait() }

func startProcess(*pty.Cmd) (func() error, error) {
	return nil, errors.New("Terminal sessions require Windows or Linux.")
}
