//go:build windows

package screen

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"
)

// cursorAPI is the slice of Win32 the cursor backend needs; captureAPI satisfies it, and tests fake it.
type cursorAPI interface {
	getSystemMetrics(index int) int
	getDC(hwnd uintptr) uintptr
	releaseDC(hwnd, dc uintptr)
	deleteObject(obj uintptr)
	getDIBits(dc, bmp uintptr, start, lines int, pixels *byte, info *bitmapInfo) int
	getCursorInfo(ci *cursorInfo) bool
	getIconInfo(hIcon uintptr, ii *iconInfo) bool
}

type winCursorBackend struct{ api cursorAPI }

func newCursorBackend() cursorBackend { return winCursorBackend{api: winCaptureAPI{}} }

// begin pins the poller to one OS thread with per-monitor DPI awareness, so cursor coordinates match the capture
// thread's physical pixels without changing the process-wide DPI policy.
func (winCursorBackend) begin() func() {
	runtime.LockOSThread()
	old := call(user, "SetThreadDpiAwarenessContext", ^uintptr(3))
	return func() {
		if old != 0 {
			call(user, "SetThreadDpiAwarenessContext", old)
		}
		runtime.UnlockOSThread()
	}
}

func (b winCursorBackend) sample() (CursorSample, bool) {
	ci := cursorInfo{Size: uint32(unsafe.Sizeof(cursorInfo{}))}
	if !b.api.getCursorInfo(&ci) {
		return CursorSample{}, false
	}
	w, h := b.api.getSystemMetrics(0), b.api.getSystemMetrics(1)
	if w <= 0 || h <= 0 {
		return CursorSample{}, false
	}
	return CursorSample{
		Handle:  ci.HCursor,
		X:       clamp01(float64(ci.ScreenPos.X) / float64(w)),
		Y:       clamp01(float64(ci.ScreenPos.Y) / float64(h)),
		Visible: ci.Flags&cursorShowing != 0 && ci.HCursor != 0,
	}, true
}

func clamp01(v float64) float64 { return min(1, max(0, v)) }

func (b winCursorBackend) shape(handle uintptr) (CursorShape, error) {
	var ii iconInfo
	if !b.api.getIconInfo(handle, &ii) {
		return CursorShape{}, errors.New("GetIconInfo failed")
	}
	defer func() {
		if ii.HbmMask != 0 {
			b.api.deleteObject(ii.HbmMask)
		}
		if ii.HbmColor != 0 {
			b.api.deleteObject(ii.HbmColor)
		}
	}()
	dc := b.api.getDC(0)
	if dc == 0 {
		return CursorShape{}, errors.New("GetDC failed")
	}
	defer b.api.releaseDC(0, dc)

	mono := ii.HbmColor == 0
	primary := ii.HbmColor
	if mono {
		primary = ii.HbmMask
	}
	// A call without a pixel buffer only reports the bitmap size.
	probe := bitmapInfo{Size: 40}
	if b.api.getDIBits(dc, primary, 0, 0, nil, &probe) == 0 {
		return CursorShape{}, errors.New("GetDIBits size query failed")
	}
	w, rows := int(probe.Width), int(probe.Height)
	if rows < 0 {
		rows = -rows
	}
	h := rows
	if mono {
		h = rows / 2 // monochrome cursors stack the AND mask above the XOR mask
	}
	if w <= 0 || h <= 0 || w > maxCursorEdge || h > maxCursorEdge {
		return CursorShape{}, fmt.Errorf("cursor size %dx%d out of range", w, h)
	}
	var colorPx []byte
	maskRows := h
	if mono {
		maskRows = rows
	}
	maskPx, err := b.readBits(dc, ii.HbmMask, w, maskRows)
	if err != nil {
		return CursorShape{}, err
	}
	if !mono {
		if colorPx, err = b.readBits(dc, ii.HbmColor, w, h); err != nil {
			return CursorShape{}, err
		}
	}
	img, err := buildCursorImage(w, h, colorPx, maskPx)
	if err != nil {
		return CursorShape{}, err
	}
	return encodeCursorShape(img, int(ii.XHotspot), int(ii.YHotspot))
}

// readBits returns a 32-bit top-down BGRA copy of bmp.
func (b winCursorBackend) readBits(dc, bmp uintptr, w, rows int) ([]byte, error) {
	px := make([]byte, w*rows*4)
	info := bitmapInfo{Size: 40, Width: int32(w), Height: -int32(rows), Planes: 1, Bits: 32}
	if b.api.getDIBits(dc, bmp, 0, rows, &px[0], &info) != rows {
		return nil, errors.New("GetDIBits failed")
	}
	return px, nil
}
