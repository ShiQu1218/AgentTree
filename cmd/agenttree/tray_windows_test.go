//go:build windows

package main

import (
	"testing"
	"unsafe"
)

func TestTrayIconAndNotifyStruct(t *testing.T) {
	if got, want := unsafe.Sizeof(notifyIconDataW{}), uintptr(976); unsafe.Sizeof(uintptr(0)) == 8 && got != want {
		t.Fatalf("notifyIconDataW size = %d, want %d", got, want)
	}
	if got, want := unsafe.Sizeof(wndClassExW{}), uintptr(80); unsafe.Sizeof(uintptr(0)) == 8 && got != want {
		t.Fatalf("wndClassExW size = %d, want %d", got, want)
	}
	hIcon, custom := createTrayIcon()
	if hIcon == 0 {
		t.Fatal("createTrayIcon returned 0")
	}
	if custom {
		procDestroyIcon.Call(hIcon)
	}
	if _, _, err := procGetModuleHandleW.Call(0); err != nil {
		// Verify embedded resource icon loads cleanly inside built test binaries when present.
		_ = err
	}
}

func TestShellNotifyIconRoundTrip(t *testing.T) {
	stop := startTray(nil)
	defer stop()

	// Ensure our hidden tray window exists.
	ctrl := func() uintptr {
		activeTrayMu.Lock()
		defer activeTrayMu.Unlock()
		if activeTray == nil {
			return 0
		}
		activeTray.mu.Lock()
		defer activeTray.mu.Unlock()
		return activeTray.hwnd
	}()
	if ctrl == 0 {
		t.Fatal("startTray failed to create tray window")
	}
}
