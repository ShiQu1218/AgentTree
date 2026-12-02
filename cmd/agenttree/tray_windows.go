//go:build windows

package main

import (
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ShiQu1218/AgentTree/internal/install"
	"golang.org/x/sys/windows"
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmContextMenu   = 0x007B
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmTrayIcon      = 0x0400 + 1

	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNonotify    = 0x0080
	tpmReturnCmd   = 0x0100

	idiApplication = 32512

	menuOpen    = 1
	menuRestart = 2
	menuQuit    = 3

	trayClassName = "AgentTreeTrayWindow"
	trayTitle     = "AgentTree"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW    = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW    = user32.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32.NewProc("DefWindowProcW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procFindWindowW         = user32.NewProc("FindWindowW")
	procLoadIconW           = user32.NewProc("LoadIconW")
	procCreateIcon          = user32.NewProc("CreateIcon")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procRegisterWindowMsgW  = user32.NewProc("RegisterWindowMessageW")
	procShellNotifyIconW    = shell32.NewProc("Shell_NotifyIconW")

	procChangeWindowMessageFilterEx = user32.NewProc("ChangeWindowMessageFilterEx")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type notifyIconDataW struct {
	cbSize           uint32
	hwnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

type trayController struct {
	mu             sync.Mutex
	hwnd           uintptr
	hIcon          uintptr
	customIcon     bool
	nid            notifyIconDataW
	taskbarCreated uint32
	onStop         func()
	stopped        bool
	closed         bool
}

var (
	activeTrayMu sync.Mutex
	activeTray   *trayController
)

var wndProcCallback = syscall.NewCallback(func(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.Lock()
	ctrl := activeTray
	activeTrayMu.Unlock()
	if ctrl != nil {
		return ctrl.handleMessage(hwnd, msg, wParam, lParam)
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
})

// startTray shows an AgentTree icon in the Windows notification area while the
// daemon runs, allowing users to open the canvas, restart, or quit AgentTree.
func startTray(onStop func()) func() {
	ready := make(chan struct{})
	done := make(chan struct{})
	ctrl := &trayController{onStop: onStop}

	activeTrayMu.Lock()
	activeTray = ctrl
	activeTrayMu.Unlock()

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)

		if !ctrl.init() {
			close(ready)
			return
		}
		close(ready)

		var m winMsg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
		ctrl.cleanup()
	}()

	<-ready
	return func() {
		ctrl.mu.Lock()
		hwnd := ctrl.hwnd
		ctrl.closed = true
		ctrl.mu.Unlock()
		if hwnd != 0 {
			procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// signalTrayClose notifies a running AgentTree tray window to remove its icon and exit.
func signalTrayClose() bool {
	classPtr, err := syscall.UTF16PtrFromString(trayClassName)
	if err != nil {
		return false
	}
	titlePtr, err := syscall.UTF16PtrFromString(trayTitle)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(classPtr)), uintptr(unsafe.Pointer(titlePtr)))
	if hwnd == 0 {
		return false
	}
	procPostMessageW.Call(hwnd, wmClose, 0, 0)
	return true
}

func (c *trayController) init() bool {
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	classPtr, err := syscall.UTF16PtrFromString(trayClassName)
	if err != nil {
		return false
	}
	titlePtr, err := syscall.UTF16PtrFromString(trayTitle)
	if err != nil {
		return false
	}

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProcCallback,
		hInstance:     hInstance,
		lpszClassName: classPtr,
	}
	// A failed registration means the class already exists in-process; CreateWindowExW still works.
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0,
		0, 0, 0, 0,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return false
	}
	// In elevated mode UIPI drops messages from standard processes; let "agenttree stop" still close it.
	if install.ProcessElevated() {
		const msgfltAllow = 1
		procChangeWindowMessageFilterEx.Call(hwnd, wmClose, msgfltAllow, 0)
	}

	hIcon, custom := createTrayIcon()
	msgPtr, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	var taskbarCreated uint32
	if msgPtr != nil {
		r, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(msgPtr)))
		taskbarCreated = uint32(r)
	}

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hwnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayIcon,
		hIcon:            hIcon,
	}
	tip, _ := syscall.UTF16FromString("AgentTree — 點擊開啟選單或關閉")
	copy(nid.szTip[:len(nid.szTip)-1], tip)

	c.mu.Lock()
	c.hwnd = hwnd
	c.hIcon = hIcon
	c.customIcon = custom
	c.nid = nid
	c.taskbarCreated = taskbarCreated
	closed := c.closed
	c.mu.Unlock()

	if closed {
		procDestroyWindow.Call(hwnd)
		return false
	}
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	return true
}

func (c *trayController) handleMessage(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if c.taskbarCreated != 0 && msg == c.taskbarCreated {
		procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&c.nid)))
		return 0
	}
	switch msg {
	case wmTrayIcon:
		switch uint32(lParam) {
		case wmLButtonDblClk:
			go func() { _ = openCanvas() }()
		case wmLButtonUp, wmRButtonUp, wmContextMenu:
			c.showMenu(hwnd)
		}
		return 0
	case wmClose:
		c.removeIconAndStop()
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		c.removeIconAndStop()
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (c *trayController) showMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendMenuString(menu, mfString, menuOpen, "開啟 AgentTree 畫布 (Open Canvas)")
	appendMenuString(menu, mfString, menuRestart, "重新啟動服務 (Restart)")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendMenuString(menu, mfString, menuQuit, "關閉 AgentTree (Quit)")

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)

	flags := uintptr(tpmReturnCmd | tpmNonotify | tpmRightButton)
	choice, _, _ := procTrackPopupMenu.Call(menu, flags, uintptr(uint32(pt.x)), uintptr(uint32(pt.y)), 0, hwnd, 0)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)

	switch choice {
	case menuOpen:
		go func() { _ = openCanvas() }()
	case menuRestart:
		go restartFromTray()
	case menuQuit:
		c.removeIconAndStop()
		procDestroyWindow.Call(hwnd)
	}
}

func (c *trayController) removeIconAndStop() {
	c.mu.Lock()
	nid := c.nid
	onStop := c.onStop
	already := c.stopped
	c.stopped = true
	c.mu.Unlock()

	if nid.hwnd != 0 {
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}
	if !already && onStop != nil {
		onStop()
	}
}

func (c *trayController) cleanup() {
	c.mu.Lock()
	nid := c.nid
	hIcon := c.hIcon
	custom := c.customIcon
	c.hwnd = 0
	c.nid.hwnd = 0
	c.hIcon = 0
	c.mu.Unlock()

	if nid.hwnd != 0 {
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}
	if custom && hIcon != 0 {
		procDestroyIcon.Call(hIcon)
	}
}

func appendMenuString(menu uintptr, flags uintptr, id uintptr, label string) {
	p, err := syscall.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
}

func restartFromTray() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "restart")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
	}
}

// createTrayIcon loads the embedded executable icon resource (ID 1) or
// synthesizes a crisp 32x32 BGRA tray icon depicting a green tile with three
// connected tree nodes, falling back to IDI_APPLICATION if needed.
func createTrayIcon() (uintptr, bool) {
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	if hInstance != 0 {
		if resIcon, _, _ := procLoadIconW.Call(hInstance, 1); resIcon != 0 {
			return resIcon, false
		}
	}

	const size = 32
	xorBits := make([]byte, size*size*4)
	andBits := make([]byte, size*(size/8))

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			inside := inRoundedRect(x, y, 2, 2, 30, 30, 6)
			if !inside {
				andBits[y*(size/8)+x/8] |= 1 << uint(7-(x%8))
				continue
			}
			// Emerald gradient (#10b981 -> #059669)
			r, g, b := byte(0x10), byte(0xb9), byte(0x81)
			if x+y > 32 {
				r, g, b = 0x05, 0x96, 0x69
			}
			// Subtle border
			if !inRoundedRect(x, y, 3, 3, 29, 29, 5) {
				r, g, b = 0x04, 0x78, 0x57
			}
			// Connected 3-node tree graph in white
			if inSegment(x, y, 9, 16, 22, 10, 1.3) ||
				inSegment(x, y, 9, 16, 22, 22, 1.3) ||
				inCircle(x, y, 9, 16, 3.2) ||
				inCircle(x, y, 22, 10, 3.2) ||
				inCircle(x, y, 22, 22, 3.2) {
				r, g, b = 0xff, 0xff, 0xff
			}
			i := (y*size + x) * 4
			xorBits[i+0] = b
			xorBits[i+1] = g
			xorBits[i+2] = r
			xorBits[i+3] = 0xff
		}
	}

	hIcon, _, _ := procCreateIcon.Call(
		hInstance,
		size, size, 1, 32,
		uintptr(unsafe.Pointer(&andBits[0])),
		uintptr(unsafe.Pointer(&xorBits[0])),
	)
	if hIcon != 0 {
		return hIcon, true
	}
	fallback, _, _ := procLoadIconW.Call(0, idiApplication)
	return fallback, false
}

func inRoundedRect(x, y, x0, y0, x1, y1, radius int) bool {
	if x < x0 || x >= x1 || y < y0 || y >= y1 {
		return false
	}
	cx, cy := x, y
	if x < x0+radius {
		cx = x0 + radius
	} else if x >= x1-radius {
		cx = x1 - radius - 1
	}
	if y < y0+radius {
		cy = y0 + radius
	} else if y >= y1-radius {
		cy = y1 - radius - 1
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= radius*radius
}

func inCircle(x, y int, cx, cy, r float64) bool {
	dx := float64(x) + 0.5 - cx
	dy := float64(y) + 0.5 - cy
	return dx*dx+dy*dy <= r*r
}

func inSegment(x, y int, x1, y1, x2, y2, halfWidth float64) bool {
	px, py := float64(x)+0.5, float64(y)+0.5
	vx, vy := x2-x1, y2-y1
	wx, wy := px-x1, py-y1
	lenSq := vx*vx + vy*vy
	if lenSq == 0 {
		return false
	}
	t := (wx*vx + wy*vy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	dx := px - (x1 + t*vx)
	dy := py - (y1 + t*vy)
	return dx*dx+dy*dy <= halfWidth*halfWidth
}
