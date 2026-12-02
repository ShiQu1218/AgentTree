package install

import "errors"

// ElevationStatus describes the optional Windows elevated mode, in which AgentTree
// starts with administrator rights at sign-in so remote control reaches elevated windows.
type ElevationStatus struct {
	// Supported: this computer can use elevated mode (Windows, signed in with an administrator account).
	Supported bool `json:"supported"`
	// Enabled: AgentTree is registered to start with administrator rights at sign-in.
	Enabled bool `json:"enabled"`
	// Running: the current process has administrator rights.
	Running bool `json:"running"`
}

// ErrNeedsAdmin is returned when an elevated-mode change runs without administrator rights.
var ErrNeedsAdmin = errors.New("changing elevated mode needs administrator rights")

// ErrNotAdminAccount means the signed-in Windows account is not an administrator, so elevating
// would run AgentTree as a different user with a different profile.
var ErrNotAdminAccount = errors.New("elevated mode needs a Windows account that is a member of Administrators")

// ErrInstallNeedsAdmin is returned when an install runs without administrator rights while
// elevated mode is on: only an administrator may refresh the copy the elevated task runs.
var ErrInstallNeedsAdmin = errors.New("elevated mode is on, so installing or updating AgentTree needs administrator rights; " +
	"approve the administrator prompt, or turn elevated mode off first with \"agenttree unelevate\"")
