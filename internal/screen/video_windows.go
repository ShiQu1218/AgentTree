//go:build windows

package screen

import (
	"fmt"
	"runtime"
)

func videoDesktopSize() (int, int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old := call(user, "SetThreadDpiAwarenessContext", ^uintptr(3))
	if old != 0 {
		defer call(user, "SetThreadDpiAwarenessContext", old)
	}
	// ddagrab output 0 is not guaranteed to be the primary on a multi-monitor desktop.
	if call(user, "GetSystemMetrics", 80) != 1 {
		return 0, 0, fmt.Errorf("GPU video currently requires one active display; use JPEG for multiple displays")
	}
	w, h := int(call(user, "GetSystemMetrics", 0)), int(call(user, "GetSystemMetrics", 1))
	if w < 2 || h < 2 {
		return 0, 0, fmt.Errorf("no primary display")
	}
	return w, h, nil
}
