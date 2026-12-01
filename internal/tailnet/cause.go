package tailnet

import (
	"errors"
	"os/exec"
)

// Causes of ErrUnavailable that the person can act on.
const (
	CauseNotInstalled = "not-installed"
	CauseStopped      = "stopped"
	CauseSignedOut    = "signed-out"
	CauseStarting     = "starting"
)

// backendState is Tailscale's own state when it is not running.
type backendState string

func (s backendState) Error() string { return `backend state "` + string(s) + `"` }

// Cause names why Tailscale is unavailable, or "" when the error says nothing more specific.
func Cause(err error) string {
	if errors.Is(err, exec.ErrNotFound) {
		return CauseNotInstalled
	}
	var state backendState
	if !errors.As(err, &state) {
		return ""
	}
	switch state {
	case "Stopped":
		return CauseStopped
	case "NeedsLogin", "NoState", "NeedsMachineAuth":
		return CauseSignedOut
	case "Starting":
		return CauseStarting
	}
	return ""
}
