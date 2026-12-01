//go:build windows

package screen

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dxgi                  = windows.NewLazySystemDLL("dxgi.dll")
	procCreateDXGIFactory = dxgi.NewProc("CreateDXGIFactory")

	// IID_IDXGIFactory {7b7166ec-21c7-44ae-b21a-c9ae321ae369}
	iidDXGIFactory = windows.GUID{Data1: 0x7b7166ec, Data2: 0x21c7, Data3: 0x44ae, Data4: [8]byte{0xb2, 0x1a, 0xc9, 0xae, 0x32, 0x1a, 0xe3, 0x69}}
)

// Vtable slots: IUnknown 0-2, IDXGIObject 3-6, then the interface's own methods.
const (
	comRelease           = 2
	dxgiFactoryEnumAdpt  = 7
	dxgiAdapterEnumOut   = 7
	dxgiOutputGetDesc    = 7
	dxgiMaxOutputsToScan = 16
)

// dxgiOutputDesc matches DXGI_OUTPUT_DESC.
type dxgiOutputDesc struct {
	DeviceName         [32]uint16
	DesktopCoordinates winRect
	AttachedToDesktop  int32
	Rotation           uint32
	Monitor            uintptr
}

// loadPtr reads the pointer-sized value stored at a native (non-Go) address.
func loadPtr(addr uintptr) uintptr {
	return *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&addr)))
}

// comCall invokes the method at vtable slot on a native COM object.
func comCall(obj uintptr, slot int, args ...uintptr) uintptr {
	fn := loadPtr(loadPtr(obj) + uintptr(slot)*unsafe.Sizeof(uintptr(0)))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

// dxgiOutputs lists the desktop rectangles of the default adapter's outputs in DXGI order, which is the order
// ffmpeg's ddagrab output_idx uses. It returns nil when DXGI is unavailable.
func dxgiOutputs() []Display {
	var factory uintptr
	if hr, _, _ := procCreateDXGIFactory.Call(uintptr(unsafe.Pointer(&iidDXGIFactory)), uintptr(unsafe.Pointer(&factory))); hr != 0 || factory == 0 {
		return nil
	}
	defer comCall(factory, comRelease)
	var adapter uintptr
	if comCall(factory, dxgiFactoryEnumAdpt, 0, uintptr(unsafe.Pointer(&adapter))) != 0 || adapter == 0 {
		return nil
	}
	defer comCall(adapter, comRelease)
	var outputs []Display
	for i := 0; i < dxgiMaxOutputsToScan; i++ {
		var output uintptr
		if comCall(adapter, dxgiAdapterEnumOut, uintptr(i), uintptr(unsafe.Pointer(&output))) != 0 || output == 0 {
			break
		}
		var desc dxgiOutputDesc
		hr := comCall(output, dxgiOutputGetDesc, uintptr(unsafe.Pointer(&desc)))
		comCall(output, comRelease)
		if hr != 0 {
			break
		}
		r := desc.DesktopCoordinates
		outputs = append(outputs, Display{X: int(r.Left), Y: int(r.Top), Width: int(r.Right - r.Left), Height: int(r.Bottom - r.Top)})
	}
	return outputs
}

// videoDesktopSize returns the physical size of display and the ddagrab output index that captures it.
// shortcut: only outputs of the default graphics adapter can be matched; a monitor wired to another GPU is
// refused with a clear error. Upgrade by passing ddagrab an explicit adapter via -init_hw_device.
func videoDesktopSize(display int) (int, int, int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old := call(user, "SetThreadDpiAwarenessContext", ^uintptr(3))
	if old != 0 {
		defer call(user, "SetThreadDpiAwarenessContext", old)
	}
	displays := ListDisplays()
	outputs := dxgiOutputs()
	if outputs == nil && display == 0 && len(displays) == 1 {
		// DXGI is unavailable, but a lone monitor is output 0 by construction.
		outputs = displays
	}
	d, output, err := resolveVideoOutput(displays, display, outputs)
	if err != nil {
		return 0, 0, 0, err
	}
	if d.Width < 2 || d.Height < 2 {
		return 0, 0, 0, fmt.Errorf("display %d has no area", display)
	}
	return d.Width, d.Height, output, nil
}
