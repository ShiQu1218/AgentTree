//go:build windows

package screen

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	hwndMessage                = ^uintptr(2) // HWND_MESSAGE = (HWND)-3
	pmRemove                   = 0x0001      // PM_REMOVE
	defaultMessagePumpInterval = 15 * time.Millisecond
)

// winMsg matches the Win32 MSG structure layout (48 bytes on 64-bit, 28 bytes on 32-bit).
type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

var (
	kernel = windows.NewLazySystemDLL("kernel32.dll")

	procSetThreadDpiAwarenessContext = user.NewProc("SetThreadDpiAwarenessContext")
	procCreateWindowExW              = user.NewProc("CreateWindowExW")
	procDestroyWindow                = user.NewProc("DestroyWindow")
	procPeekMessageW                 = user.NewProc("PeekMessageW")
	procTranslateMessage             = user.NewProc("TranslateMessage")
	procDispatchMessageW             = user.NewProc("DispatchMessageW")
	procSendInput                    = user.NewProc("SendInput")
	procOpenClipboard                = user.NewProc("OpenClipboard")
	procCloseClipboard               = user.NewProc("CloseClipboard")
	procEmptyClipboard               = user.NewProc("EmptyClipboard")
	procIsClipboardFormatAvailable   = user.NewProc("IsClipboardFormatAvailable")
	procGetClipboardData             = user.NewProc("GetClipboardData")
	procSetClipboardData             = user.NewProc("SetClipboardData")

	procGlobalAlloc  = kernel.NewProc("GlobalAlloc")
	procGlobalFree   = kernel.NewProc("GlobalFree")
	procGlobalLock   = kernel.NewProc("GlobalLock")
	procGlobalUnlock = kernel.NewProc("GlobalUnlock")
	procGlobalSize   = kernel.NewProc("GlobalSize")
)

type win32Backend struct{}

func (win32Backend) setThreadDpiAwareness(ctx uintptr) uintptr {
	r, _, _ := procSetThreadDpiAwarenessContext.Call(ctx)
	return r
}

func (win32Backend) createClipboardWindow() (uintptr, error) {
	className, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		return 0, err
	}
	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		0,
		0,
		0, 0, 0, 0,
		hwndMessage,
		0, 0, 0,
	)
	if hwnd == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return 0, fmt.Errorf("CreateWindowExW clipboard owner failed: %w", callErr)
		}
		return 0, errors.New("CreateWindowExW clipboard owner failed")
	}
	return hwnd, nil
}

func (win32Backend) destroyClipboardWindow(hwnd uintptr) {
	if hwnd != 0 {
		procDestroyWindow.Call(hwnd)
	}
}

func (win32Backend) pumpMessages(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var msg winMsg
	for i := 0; i < 64; i++ {
		r, _, _ := procPeekMessageW.Call(
			uintptr(unsafe.Pointer(&msg)),
			0,
			0,
			0,
			pmRemove,
		)
		if r == 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (win32Backend) displays() []Display { return ListDisplays() }

func (win32Backend) sendInputs(inputs []winInput) error {
	if len(inputs) == 0 {
		return nil
	}
	const maxBatch = 128
	cbSize := unsafe.Sizeof(winInput{})
	for start := 0; start < len(inputs); start += maxBatch {
		end := start + maxBatch
		if end > len(inputs) {
			end = len(inputs)
		}
		chunk := inputs[start:end]
		sent, _, err := procSendInput.Call(
			uintptr(len(chunk)),
			uintptr(unsafe.Pointer(&chunk[0])),
			cbSize,
		)
		if err := classifySendInputError(sent, uintptr(len(chunk)), err); err != nil {
			return err
		}
	}
	return nil
}

// classifySendInputError turns a short SendInput count into an error. UIPI blocking reports either
// ERROR_ACCESS_DENIED or no error at all, so both mean ErrInputBlocked; any other Win32 error is a real failure.
func classifySendInputError(sent, total uintptr, err error) error {
	if sent == total {
		return nil
	}
	if err == nil || err == windows.ERROR_SUCCESS || err == windows.ERROR_ACCESS_DENIED {
		return fmt.Errorf("%w: SendInput injected %d/%d events", ErrInputBlocked, sent, total)
	}
	return fmt.Errorf("SendInput injected %d/%d events: %w", sent, total, err)
}

func (win32Backend) openClipboard(hwnd uintptr) error {
	if hwnd == 0 {
		return errors.New("OpenClipboard requires a non-null owner window")
	}
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		r, _, err := procOpenClipboard.Call(hwnd)
		if r != 0 {
			return nil
		}
		lastErr = err
		if attempt < 4 {
			time.Sleep(2 * time.Millisecond)
		}
	}
	if lastErr != nil && lastErr != windows.ERROR_SUCCESS {
		return fmt.Errorf("OpenClipboard failed: %w", lastErr)
	}
	return errors.New("OpenClipboard failed")
}

func (win32Backend) closeClipboard() error {
	r, _, err := procCloseClipboard.Call()
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return fmt.Errorf("CloseClipboard failed: %w", err)
		}
		return errors.New("CloseClipboard failed")
	}
	return nil
}

func (win32Backend) emptyClipboard() error {
	r, _, err := procEmptyClipboard.Call()
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return fmt.Errorf("EmptyClipboard failed: %w", err)
		}
		return errors.New("EmptyClipboard failed")
	}
	return nil
}

func (win32Backend) isFormatAvailable(format uint32) bool {
	r, _, _ := procIsClipboardFormatAvailable.Call(uintptr(format))
	return r != 0
}

func (win32Backend) getClipboardData(format uint32) (uintptr, error) {
	r, _, err := procGetClipboardData.Call(uintptr(format))
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return 0, fmt.Errorf("GetClipboardData failed: %w", err)
		}
		return 0, errors.New("GetClipboardData failed")
	}
	return r, nil
}

func (win32Backend) setClipboardData(format uint32, hMem uintptr) error {
	r, _, err := procSetClipboardData.Call(uintptr(format), hMem)
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return fmt.Errorf("SetClipboardData failed: %w", err)
		}
		return errors.New("SetClipboardData failed")
	}
	return nil
}

func (win32Backend) globalAlloc(flags uint32, size uintptr) (uintptr, error) {
	r, _, err := procGlobalAlloc.Call(uintptr(flags), size)
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return 0, fmt.Errorf("GlobalAlloc failed: %w", err)
		}
		return 0, errors.New("GlobalAlloc failed")
	}
	return r, nil
}

func (win32Backend) globalFree(hMem uintptr) {
	if hMem != 0 {
		procGlobalFree.Call(hMem)
	}
}

func (win32Backend) globalLock(hMem uintptr) (unsafe.Pointer, error) {
	r, _, err := procGlobalLock.Call(hMem)
	if r == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return nil, fmt.Errorf("GlobalLock failed: %w", err)
		}
		return nil, errors.New("GlobalLock failed")
	}
	// r addresses global memory outside the Go heap. Reinterpreting the word avoids the
	// uintptr-to-Pointer conversion that go vet cannot prove safe; the GC ignores the address.
	return *(*unsafe.Pointer)(unsafe.Pointer(&r)), nil
}

func (win32Backend) globalUnlock(hMem uintptr) {
	if hMem != 0 {
		procGlobalUnlock.Call(hMem)
	}
}

func (win32Backend) globalSize(hMem uintptr) uintptr {
	r, _, _ := procGlobalSize.Call(hMem)
	return r
}

type desktopOp struct {
	fn   func(*desktopState) error
	done chan error
}

// Desktop manages native Windows input injection, per-controller held keys/buttons,
// and clipboard access on a dedicated DPI-aware OS thread.
type Desktop struct {
	mu     sync.Mutex
	closed bool
	ops    chan desktopOp
	done   chan struct{}
}

// NewDesktop initializes a Desktop bound to a dedicated OS thread with per-monitor DPI awareness.
func NewDesktop() (*Desktop, error) {
	return newDesktopWithBackendAndPumpInterval(win32Backend{}, defaultMessagePumpInterval)
}

func newDesktopWithBackend(b desktopBackend) (*Desktop, error) {
	return newDesktopWithBackendAndPumpInterval(b, defaultMessagePumpInterval)
}

func newDesktopWithBackendAndPumpInterval(b desktopBackend, pumpInterval time.Duration) (*Desktop, error) {
	if b == nil {
		return nil, errors.New("nil desktop backend")
	}
	if pumpInterval <= 0 {
		pumpInterval = defaultMessagePumpInterval
	}
	d := &Desktop{
		ops:  make(chan desktopOp),
		done: make(chan struct{}),
	}
	initErr := make(chan error, 1)
	go func() {
		defer close(d.done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		oldDpi := b.setThreadDpiAwareness(^uintptr(3))
		if oldDpi != 0 {
			defer b.setThreadDpiAwareness(oldDpi)
		}

		hwnd, err := b.createClipboardWindow()
		if err != nil || hwnd == 0 {
			if err == nil {
				err = errors.New("createClipboardWindow returned null HWND")
			}
			initErr <- err
			return
		}
		defer b.destroyClipboardWindow(hwnd)

		state := newDesktopStateWithHWND(b, hwnd)
		b.pumpMessages(hwnd)
		initErr <- nil

		ticker := time.NewTicker(pumpInterval)
		defer ticker.Stop()

		for {
			select {
			case op, ok := <-d.ops:
				if !ok {
					b.pumpMessages(hwnd)
					return
				}
				op.done <- op.fn(state)
				b.pumpMessages(hwnd)
			case <-ticker.C:
				b.pumpMessages(hwnd)
			}
		}
	}()
	if err := <-initErr; err != nil {
		<-d.done
		return nil, err
	}
	return d, nil
}

func (d *Desktop) do(fn func(*desktopState) error) error {
	if d == nil {
		return ErrUnavailable
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ErrDesktopClosed
	}
	op := desktopOp{
		fn:   fn,
		done: make(chan error, 1),
	}
	d.ops <- op
	d.mu.Unlock()
	return <-op.done
}

// Apply validates and injects a single Input event on the Desktop's OS thread.
func (d *Desktop) Apply(in Input) error {
	if err := ValidateInput(in); err != nil {
		return err
	}
	return d.do(func(s *desktopState) error {
		return s.apply(in)
	})
}

// Release releases all mouse buttons and keys currently held by this Desktop session.
func (d *Desktop) Release() error {
	return d.do(func(s *desktopState) error {
		return s.releaseAll()
	})
}

// ReadClipboard reads the current plain-text Unicode string from the Windows clipboard.
func (d *Desktop) ReadClipboard() (string, error) {
	var out string
	err := d.do(func(s *desktopState) error {
		var err error
		out, err = s.readClipboard()
		return err
	})
	return out, err
}

// WriteClipboard writes a plain-text Unicode string to the Windows clipboard.
func (d *Desktop) WriteClipboard(text string) error {
	if err := validateClipboardText(text); err != nil {
		return err
	}
	return d.do(func(s *desktopState) error {
		return s.writeClipboard(text)
	})
}

// Close releases any held keys/buttons and shuts down the Desktop's OS thread.
func (d *Desktop) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		<-d.done
		return nil
	}
	d.closed = true
	op := desktopOp{
		fn: func(s *desktopState) error {
			return s.releaseAll()
		},
		done: make(chan error, 1),
	}
	d.ops <- op
	close(d.ops)
	d.mu.Unlock()

	err := <-op.done
	<-d.done
	return err
}
