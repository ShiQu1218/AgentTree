//go:build windows

package screen

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user = windows.NewLazySystemDLL("user32.dll")
	gdi  = windows.NewLazySystemDLL("gdi32.dll")
)

func call(dll *windows.LazyDLL, name string, args ...uintptr) uintptr {
	r, _, _ := dll.NewProc(name).Call(args...)
	return r
}

func Supported() bool { return true }

const (
	cursorShowing      = 0x00000001
	diNormal           = 0x0003
	srcCopy            = 0x00cc0020
	captureBlt         = 0x40000000
	defaultFPSInterval = time.Second / 30
)

type point struct {
	X, Y int32
}

type cursorInfo struct {
	Size      uint32
	Flags     uint32
	HCursor   uintptr
	ScreenPos point
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type bitmapInfo struct {
	Size                   uint32
	Width, Height          int32
	Planes, Bits           uint16
	Compression, ImageSize uint32
	X, Y                   int32
	Used, Important        uint32
}

type captureAPI interface {
	monitors() []Display
	getDC(hwnd uintptr) uintptr
	releaseDC(hwnd, dc uintptr)
	createCompatibleDC(dc uintptr) uintptr
	deleteDC(dc uintptr)
	createCompatibleBitmap(dc uintptr, w, h int) uintptr
	deleteObject(obj uintptr)
	selectObject(dc, obj uintptr) uintptr
	bitBlt(dstDC uintptr, x, y, w, h int, srcDC uintptr, sx, sy int, rop uint32) bool
	getDIBits(dc, bmp uintptr, start, lines int, pixels *byte, info *bitmapInfo) int
	getCursorInfo(ci *cursorInfo) bool
	getIconInfo(hIcon uintptr, ii *iconInfo) bool
	drawIconEx(dc uintptr, x, y int, hIcon uintptr, w, h int, step uint32, br uintptr, flags uint32) bool
}

type winCaptureAPI struct{}

func (winCaptureAPI) monitors() []Display { return ListDisplays() }

func (winCaptureAPI) getDC(hwnd uintptr) uintptr {
	return call(user, "GetDC", hwnd)
}

func (winCaptureAPI) releaseDC(hwnd, dc uintptr) {
	call(user, "ReleaseDC", hwnd, dc)
}

func (winCaptureAPI) createCompatibleDC(dc uintptr) uintptr {
	return call(gdi, "CreateCompatibleDC", dc)
}

func (winCaptureAPI) deleteDC(dc uintptr) {
	call(gdi, "DeleteDC", dc)
}

func (winCaptureAPI) createCompatibleBitmap(dc uintptr, w, h int) uintptr {
	return call(gdi, "CreateCompatibleBitmap", dc, uintptr(w), uintptr(h))
}

func (winCaptureAPI) deleteObject(obj uintptr) {
	call(gdi, "DeleteObject", obj)
}

func (winCaptureAPI) selectObject(dc, obj uintptr) uintptr {
	return call(gdi, "SelectObject", dc, obj)
}

func (winCaptureAPI) bitBlt(dstDC uintptr, x, y, w, h int, srcDC uintptr, sx, sy int, rop uint32) bool {
	return call(gdi, "BitBlt", dstDC, uintptr(x), uintptr(y), uintptr(w), uintptr(h), srcDC, uintptr(sx), uintptr(sy), uintptr(rop)) != 0
}

func (winCaptureAPI) getDIBits(dc, bmp uintptr, start, lines int, pixels *byte, info *bitmapInfo) int {
	r, _, _ := gdi.NewProc("GetDIBits").Call(
		dc,
		bmp,
		uintptr(start),
		uintptr(lines),
		uintptr(unsafe.Pointer(pixels)),
		uintptr(unsafe.Pointer(info)),
		0,
	)
	return int(r)
}

func (winCaptureAPI) getCursorInfo(ci *cursorInfo) bool {
	return call(user, "GetCursorInfo", uintptr(unsafe.Pointer(ci))) != 0
}

func (winCaptureAPI) getIconInfo(hIcon uintptr, ii *iconInfo) bool {
	return call(user, "GetIconInfo", hIcon, uintptr(unsafe.Pointer(ii))) != 0
}

func (winCaptureAPI) drawIconEx(dc uintptr, x, y int, hIcon uintptr, w, h int, step uint32, br uintptr, flags uint32) bool {
	return call(user, "DrawIconEx", dc, uintptr(x), uintptr(y), hIcon, uintptr(w), uintptr(h), uintptr(step), br, uintptr(flags)) != 0
}

type captureSession struct {
	api        captureAPI
	display    int
	withCursor bool
	w, h       int
	memDC      uintptr
	bitmap     uintptr
	pixels     []byte
	prevPixels []byte
	lastJPEG   []byte
	img        *image.RGBA
	buf        bytes.Buffer
}

func newCaptureSession(api captureAPI, display int, withCursor bool) *captureSession {
	return &captureSession{api: api, display: display, withCursor: withCursor}
}

func (s *captureSession) resetGDI() {
	if s.bitmap != 0 {
		s.api.deleteObject(s.bitmap)
		s.bitmap = 0
	}
	if s.memDC != 0 {
		s.api.deleteDC(s.memDC)
		s.memDC = 0
	}
	s.w = 0
	s.h = 0
	s.prevPixels = s.prevPixels[:0]
	s.lastJPEG = s.lastJPEG[:0]
}

func (s *captureSession) close() {
	s.resetGDI()
}

// drawCursor paints the visible cursor onto memDC, whose origin is (originX, originY) in virtual-desktop pixels.
func drawCursor(api captureAPI, memDC uintptr, originX, originY int) {
	ci := cursorInfo{Size: uint32(unsafe.Sizeof(cursorInfo{}))}
	if !api.getCursorInfo(&ci) || (ci.Flags&cursorShowing) == 0 || ci.HCursor == 0 {
		return
	}
	x := int(ci.ScreenPos.X) - originX
	y := int(ci.ScreenPos.Y) - originY
	var ii iconInfo
	if api.getIconInfo(ci.HCursor, &ii) {
		x -= int(ii.XHotspot)
		y -= int(ii.YHotspot)
		if ii.HbmMask != 0 {
			api.deleteObject(ii.HbmMask)
		}
		if ii.HbmColor != 0 {
			api.deleteObject(ii.HbmColor)
		}
	}
	api.drawIconEx(memDC, x, y, ci.HCursor, 0, 0, 0, 0, diNormal)
}

func (s *captureSession) captureFrame() (Frame, error) {
	mon, ok := displayByIndex(orderDisplays(s.api.monitors()), s.display)
	if !ok {
		s.resetGDI()
		return Frame{}, fmt.Errorf("display %d: %w", s.display, ErrUnknownDisplay)
	}
	w, h := mon.Width, mon.Height
	if w <= 0 || h <= 0 {
		s.resetGDI()
		return Frame{}, fmt.Errorf("display %d has no area: %dx%d", s.display, w, h)
	}
	dc := s.api.getDC(0)
	if dc == 0 {
		return Frame{}, fmt.Errorf("GetDC failed")
	}
	defer s.api.releaseDC(0, dc)

	if s.memDC == 0 || s.bitmap == 0 || s.w != w || s.h != h {
		s.resetGDI()
		mem := s.api.createCompatibleDC(dc)
		if mem == 0 {
			return Frame{}, fmt.Errorf("CreateCompatibleDC failed")
		}
		bmp := s.api.createCompatibleBitmap(dc, w, h)
		if bmp == 0 {
			s.api.deleteDC(mem)
			return Frame{}, fmt.Errorf("CreateCompatibleBitmap failed")
		}
		s.memDC = mem
		s.bitmap = bmp
		s.w = w
		s.h = h
	}

	old := s.api.selectObject(s.memDC, s.bitmap)
	if old == 0 || old == ^uintptr(0) {
		s.resetGDI()
		return Frame{}, fmt.Errorf("SelectObject failed")
	}
	// The screen DC spans the virtual desktop, so the monitor is selected by its origin.
	blitted := s.api.bitBlt(s.memDC, 0, 0, w, h, dc, mon.X, mon.Y, srcCopy|captureBlt)
	if blitted && s.withCursor {
		drawCursor(s.api, s.memDC, mon.X, mon.Y)
	}
	s.api.selectObject(s.memDC, old)
	if !blitted {
		s.resetGDI()
		return Frame{}, fmt.Errorf("BitBlt failed")
	}

	needPixels := w * h * 4
	if cap(s.pixels) < needPixels {
		s.pixels = make([]byte, needPixels)
	} else {
		s.pixels = s.pixels[:needPixels]
	}

	info := bitmapInfo{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, Bits: 32}
	lines := s.api.getDIBits(dc, s.bitmap, 0, h, &s.pixels[0], &info)
	if lines != h {
		s.resetGDI()
		return Frame{}, fmt.Errorf("GetDIBits failed")
	}

	if len(s.prevPixels) == needPixels && len(s.lastJPEG) > 0 && bytes.Equal(s.pixels, s.prevPixels) {
		return Frame{
			JPEG:   bytes.Clone(s.lastJPEG),
			Width:  w,
			Height: h,
		}, nil
	}

	w2, h2 := scaleDimensions(w, h, 1920)
	if s.img == nil || s.img.Bounds().Dx() != w2 || s.img.Bounds().Dy() != h2 {
		s.img = image.NewRGBA(image.Rect(0, 0, w2, h2))
	}
	// shortcut: nearest-neighbor scaling can lose fine text; upgrade sampling if readability suffers.
	bgraToRGBA(s.img, s.pixels, w, h)

	s.buf.Reset()
	if err := jpeg.Encode(&s.buf, s.img, &jpeg.Options{Quality: 60}); err != nil {
		return Frame{}, err
	}
	if cap(s.prevPixels) < needPixels {
		s.prevPixels = make([]byte, needPixels)
	} else {
		s.prevPixels = s.prevPixels[:needPixels]
	}
	copy(s.prevPixels, s.pixels)
	s.lastJPEG = append(s.lastJPEG[:0], s.buf.Bytes()...)

	return Frame{
		JPEG:   bytes.Clone(s.lastJPEG),
		Width:  w,
		Height: h,
	}, nil
}

// CaptureFrames streams the primary monitor without the cursor; viewers render it locally from the control socket.
func CaptureFrames(ctx context.Context) <-chan Frame { return captureFrames(ctx, 0, false) }

// CaptureDisplayFrames streams one monitor without the cursor.
func CaptureDisplayFrames(ctx context.Context, display int) <-chan Frame {
	return captureFrames(ctx, display, false)
}

// CaptureFramesWithCursor is for one-shot screenshots, where the agent needs to see the cursor in the pixels.
func CaptureFramesWithCursor(ctx context.Context) <-chan Frame { return captureFrames(ctx, 0, true) }

// captureFrames owns its GDI resources on a single OS thread, optionally draws the visible cursor,
// pairs each JPEG with the physical dimensions of the selected monitor, and never writes frames to disk.
func captureFrames(ctx context.Context, display int, withCursor bool) <-chan Frame {
	frames := make(chan Frame)
	go func() {
		defer close(frames)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// Per-thread DPI awareness avoids changing the daemon's process-wide UI policy.
		old := call(user, "SetThreadDpiAwarenessContext", ^uintptr(3))
		if old != 0 {
			defer call(user, "SetThreadDpiAwarenessContext", old)
		}
		sess := newCaptureSession(winCaptureAPI{}, display, withCursor)
		defer sess.close()

		ticker := time.NewTicker(defaultFPSInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			frame, err := sess.captureFrame()
			if err != nil {
				log.Printf("screen: %v", err)
				return
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return frames
}

// Capture wraps CaptureFrames for backward compatibility with view-only callers.
func Capture(ctx context.Context) <-chan []byte {
	src := CaptureFrames(ctx)
	frames := make(chan []byte)
	go func() {
		defer close(frames)
		for frame := range src {
			select {
			case frames <- frame.JPEG:
			case <-ctx.Done():
				for range src {
				}
				return
			}
		}
	}()
	return frames
}

func capture() ([]byte, error) {
	sess := newCaptureSession(winCaptureAPI{}, 0, true)
	defer sess.close()
	f, err := sess.captureFrame()
	if err != nil {
		return nil, err
	}
	return f.JPEG, nil
}
