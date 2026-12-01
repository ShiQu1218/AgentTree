//go:build !windows

package screen

// newCursorBackend returns nil: without a native cursor source the poller never starts.
func newCursorBackend() cursorBackend { return nil }
