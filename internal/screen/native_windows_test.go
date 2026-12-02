//go:build windows

package screen

import (
	"errors"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

type threadTrackingBackend struct {
	*fakeDesktopBackend
	mu        sync.Mutex
	threadIDs map[uint32]int
}

func newThreadTrackingBackend(w, h int) *threadTrackingBackend {
	return &threadTrackingBackend{
		fakeDesktopBackend: newFakeDesktopBackend(w, h),
		threadIDs:          make(map[uint32]int),
	}
}

func (t *threadTrackingBackend) recordThread() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.threadIDs[windows.GetCurrentThreadId()]++
}

func (t *threadTrackingBackend) setThreadDpiAwareness(ctx uintptr) uintptr {
	t.recordThread()
	return t.fakeDesktopBackend.setThreadDpiAwareness(ctx)
}

func (t *threadTrackingBackend) createClipboardWindow() (uintptr, error) {
	t.recordThread()
	return t.fakeDesktopBackend.createClipboardWindow()
}

func (t *threadTrackingBackend) destroyClipboardWindow(hwnd uintptr) {
	t.recordThread()
	t.fakeDesktopBackend.destroyClipboardWindow(hwnd)
}

func (t *threadTrackingBackend) displays() []Display {
	t.recordThread()
	return t.fakeDesktopBackend.displays()
}

func (t *threadTrackingBackend) sendInputs(inputs []winInput) error {
	t.recordThread()
	return t.fakeDesktopBackend.sendInputs(inputs)
}

func (t *threadTrackingBackend) openClipboard(hwnd uintptr) error {
	t.recordThread()
	return t.fakeDesktopBackend.openClipboard(hwnd)
}

func TestDesktopOSThreadAffinityAndCloseLifecycle(t *testing.T) {
	tb := newThreadTrackingBackend(1920, 1080)
	d, err := newDesktopWithBackend(tb)
	if err != nil {
		t.Fatal(err)
	}

	if err := d.Apply(Input{Type: "key", Code: "ControlLeft", Down: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.Apply(Input{Type: "pointer", Kind: "down", X: 0.5, Y: 0.5, Button: 0, Width: 1920, Height: 1080}); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteClipboard("剪貼簿執行緒測試"); err != nil {
		t.Fatal(err)
	}
	got, err := d.ReadClipboard()
	if err != nil || got != "剪貼簿執行緒測試" {
		t.Fatalf("ReadClipboard = %q, err = %v", got, err)
	}

	// Close must release the held button and key on the same locked OS thread, destroy the clipboard owner HWND, and restore DPI context.
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	tb.mu.Lock()
	numThreads := len(tb.threadIDs)
	tb.mu.Unlock()
	if numThreads != 1 {
		t.Fatalf("Desktop operations ran across %d OS threads, want 1", numThreads)
	}
	if len(tb.dpiContexts) != 2 || tb.dpiContexts[0] != ^uintptr(3) || tb.dpiContexts[1] != 0x1234 {
		t.Fatalf("DPI awareness contexts = %+v, want [^uintptr(3), 0x1234]", tb.dpiContexts)
	}
	if len(tb.createdHWNDs) != 1 || tb.createdHWNDs[0] != tb.clipboardHWND {
		t.Fatalf("createdHWNDs = %v, want [%#x]", tb.createdHWNDs, tb.clipboardHWND)
	}
	if len(tb.destroyedHWNDs) != 1 || tb.destroyedHWNDs[0] != tb.clipboardHWND {
		t.Fatalf("destroyedHWNDs = %v, want [%#x]", tb.destroyedHWNDs, tb.clipboardHWND)
	}
	if len(tb.openedHWNDs) != 2 || tb.openedHWNDs[0] != tb.clipboardHWND || tb.openedHWNDs[1] != tb.clipboardHWND {
		t.Fatalf("openedHWNDs = %v, want [%#x, %#x]", tb.openedHWNDs, tb.clipboardHWND, tb.clipboardHWND)
	}

	// Last SendInput batch must be the release of left button + ControlLeft caused by Close().
	lastBatch := tb.inputs[len(tb.inputs)-1]
	if len(lastBatch) != 2 {
		t.Fatalf("Close() release batch = %+v, want 2 events", lastBatch)
	}

	// Calls after Close() must return ErrDesktopClosed.
	if err := d.Apply(Input{Type: "key", Code: "KeyA", Down: true}); !errors.Is(err, ErrDesktopClosed) {
		t.Fatalf("Apply after Close = %v, want ErrDesktopClosed", err)
	}
	if err := d.Release(); !errors.Is(err, ErrDesktopClosed) {
		t.Fatalf("Release after Close = %v, want ErrDesktopClosed", err)
	}
	if _, err := d.ReadClipboard(); !errors.Is(err, ErrDesktopClosed) {
		t.Fatalf("ReadClipboard after Close = %v, want ErrDesktopClosed", err)
	}
	if err := d.WriteClipboard("x"); !errors.Is(err, ErrDesktopClosed) {
		t.Fatalf("WriteClipboard after Close = %v, want ErrDesktopClosed", err)
	}
	// Second Close() is idempotent.
	if err := d.Close(); err != nil {
		t.Fatalf("second Close() = %v, want nil", err)
	}
}

func TestDesktopClipboardWindowInitFailureRestoresThreadState(t *testing.T) {
	tb := newThreadTrackingBackend(1920, 1080)
	tb.createWinErr = errors.New("CreateWindowExW failed")
	if d, err := newDesktopWithBackend(tb); err == nil || d != nil {
		t.Fatalf("expected error on createClipboardWindow failure, got d=%v err=%v", d, err)
	}
	if len(tb.dpiContexts) != 2 || tb.dpiContexts[0] != ^uintptr(3) || tb.dpiContexts[1] != 0x1234 {
		t.Fatalf("DPI awareness not restored on init failure: %+v", tb.dpiContexts)
	}
	if len(tb.destroyedHWNDs) != 0 {
		t.Fatalf("unexpected destroyClipboardWindow call on init failure: %v", tb.destroyedHWNDs)
	}

	// Also verify null HWND return without explicit error is rejected cleanly.
	tb2 := newThreadTrackingBackend(1920, 1080)
	tb2.clipboardHWND = 0
	if d, err := newDesktopWithBackend(tb2); err == nil || d != nil {
		t.Fatalf("expected error on null HWND from createClipboardWindow, got d=%v err=%v", d, err)
	}
	if len(tb2.dpiContexts) != 2 || tb2.dpiContexts[0] != ^uintptr(3) || tb2.dpiContexts[1] != 0x1234 {
		t.Fatalf("DPI awareness not restored on null HWND failure: %+v", tb2.dpiContexts)
	}
}

func TestClassifySendInputError(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sent, total uintptr
		err         error
		wantErr     bool
		wantBlocked bool
	}{
		{"all sent", 3, 3, windows.ERROR_SUCCESS, false, false},
		{"access denied", 0, 1, windows.ERROR_ACCESS_DENIED, true, true},
		{"silent UIPI block", 0, 1, windows.ERROR_SUCCESS, true, true},
		{"nil error short count", 1, 2, nil, true, true},
		{"other win32 error", 0, 1, windows.ERROR_INVALID_PARAMETER, true, false},
	} {
		err := classifySendInputError(tc.sent, tc.total, tc.err)
		if (err != nil) != tc.wantErr || errors.Is(err, ErrInputBlocked) != tc.wantBlocked {
			t.Errorf("%s: got %v", tc.name, err)
		}
		if tc.name == "other win32 error" && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			t.Errorf("%s: lost wrapped error: %v", tc.name, err)
		}
	}
}
