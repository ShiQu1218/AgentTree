//go:build windows

package screen

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const monitorInfoPrimary = 0x1

type winRect struct{ Left, Top, Right, Bottom int32 }

// monitorInfoEx matches MONITORINFOEXW.
type monitorInfoEx struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
	Device  [32]uint16
}

var (
	procEnumDisplayMonitors = user.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = user.NewProc("GetMonitorInfoW")

	enumMu      sync.Mutex
	enumCurrent []Display
	// The callback is created once because Go never frees syscall callbacks.
	enumCallback = syscall.NewCallback(func(hMonitor, _, _, _ uintptr) uintptr {
		info := monitorInfoEx{Size: uint32(unsafe.Sizeof(monitorInfoEx{}))}
		if r, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&info))); r == 0 {
			return 1
		}
		enumCurrent = append(enumCurrent, Display{
			Name:    windows.UTF16ToString(info.Device[:]),
			X:       int(info.Monitor.Left),
			Y:       int(info.Monitor.Top),
			Width:   int(info.Monitor.Right - info.Monitor.Left),
			Height:  int(info.Monitor.Bottom - info.Monitor.Top),
			Primary: info.Flags&monitorInfoPrimary != 0,
		})
		return 1
	})
)

// ListDisplays enumerates connected monitors in physical pixels, primary first.
func ListDisplays() []Display {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Per-thread DPI awareness keeps coordinates physical without changing the process-wide policy.
	if old := call(user, "SetThreadDpiAwarenessContext", ^uintptr(3)); old != 0 {
		defer call(user, "SetThreadDpiAwarenessContext", old)
	}
	enumMu.Lock()
	defer enumMu.Unlock()
	enumCurrent = nil
	procEnumDisplayMonitors.Call(0, 0, enumCallback, 0)
	return orderDisplays(enumCurrent)
}
