package screen

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"testing"
	"time"
	"unsafe"
)

// This opt-in check reads the current desktop but never saves or prints its pixels.
func TestCaptureDesktop(t *testing.T) {
	if os.Getenv("AGENTTREE_SCREEN_SMOKE") != "1" {
		t.Skip("requires an interactive Windows desktop")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	frames := Capture(ctx)
	start := time.Now()
	for i := 0; i < 5; i++ {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatal("desktop capture stopped")
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(frame))
			if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 1920 || cfg.Height > 1920 {
				t.Fatalf("JPEG dimensions %+v: %v", cfg, err)
			}
		case <-ctx.Done():
			t.Fatal("did not receive five frames")
		}
	}
	t.Logf("5 JPEG frames in %s; primary monitors=%d; system DPI=%d", time.Since(start), call(user, "GetSystemMetrics", 80), call(user, "GetDpiForSystem"))
	cancel()
	for range frames {
	}
}

type fakeCaptureAPI struct {
	w, h              int
	dc                uintptr
	memDC             uintptr
	bmp               uintptr
	createdDCs        int
	deletedDCs        int
	createdBitmaps    int
	deletedObjects    []uintptr
	bitBltOK          bool
	cursorShowing     bool
	cursorX, cursorY  int32
	hotX, hotY        uint32
	maskBmp, colorBmp uintptr
	drawnCursor       bool
	drawX, drawY      int
	drawInSelection   bool
	selectedObj       uintptr
	pixelSeed         byte
	monitorList       []Display
	bltSrcX, bltSrcY  int
}

func newFakeCaptureAPI(w, h int) *fakeCaptureAPI {
	return &fakeCaptureAPI{
		w:             w,
		h:             h,
		dc:            0x10,
		memDC:         0x20,
		bmp:           0x30,
		bitBltOK:      true,
		cursorShowing: true,
		cursorX:       500,
		cursorY:       300,
		hotX:          12,
		hotY:          8,
		maskBmp:       0x101,
		colorBmp:      0x102,
		pixelSeed:     40,
	}
}

func (f *fakeCaptureAPI) monitors() []Display {
	if f.monitorList != nil {
		return f.monitorList
	}
	return []Display{{Name: "primary", Width: f.w, Height: f.h, Primary: true}}
}

func (f *fakeCaptureAPI) getDC(hwnd uintptr) uintptr { return f.dc }
func (f *fakeCaptureAPI) releaseDC(hwnd, dc uintptr) {}
func (f *fakeCaptureAPI) createCompatibleDC(dc uintptr) uintptr {
	f.createdDCs++
	return f.memDC + uintptr(f.createdDCs)
}
func (f *fakeCaptureAPI) deleteDC(dc uintptr) {
	f.deletedDCs++
}
func (f *fakeCaptureAPI) createCompatibleBitmap(dc uintptr, w, h int) uintptr {
	f.createdBitmaps++
	return f.bmp + uintptr(f.createdBitmaps)
}
func (f *fakeCaptureAPI) deleteObject(obj uintptr) {
	f.deletedObjects = append(f.deletedObjects, obj)
}
func (f *fakeCaptureAPI) selectObject(dc, obj uintptr) uintptr {
	prev := f.selectedObj
	if prev == 0 {
		prev = 0x99
	}
	f.selectedObj = obj
	return prev
}
func (f *fakeCaptureAPI) bitBlt(dstDC uintptr, x, y, w, h int, srcDC uintptr, sx, sy int, rop uint32) bool {
	f.bltSrcX, f.bltSrcY = sx, sy
	return f.bitBltOK
}
func (f *fakeCaptureAPI) getDIBits(dc, bmp uintptr, start, lines int, pixels *byte, info *bitmapInfo) int {
	buf := unsafe.Slice(pixels, f.w*f.h*4)
	for i := 0; i < len(buf); i += 4 {
		buf[i] = f.pixelSeed
		buf[i+1] = 80
		buf[i+2] = 120
		buf[i+3] = 255
	}
	return lines
}
func (f *fakeCaptureAPI) getCursorInfo(ci *cursorInfo) bool {
	if f.cursorShowing {
		ci.Flags = cursorShowing
		ci.HCursor = 0x55
		ci.ScreenPos = point{X: f.cursorX, Y: f.cursorY}
	} else {
		ci.Flags = 0
	}
	return true
}
func (f *fakeCaptureAPI) getIconInfo(hIcon uintptr, ii *iconInfo) bool {
	ii.XHotspot = f.hotX
	ii.YHotspot = f.hotY
	ii.HbmMask = f.maskBmp
	ii.HbmColor = f.colorBmp
	return true
}
func (f *fakeCaptureAPI) drawIconEx(dc uintptr, x, y int, hIcon uintptr, w, h int, step uint32, br uintptr, flags uint32) bool {
	f.drawnCursor = true
	f.drawX = x
	f.drawY = y
	f.drawInSelection = f.selectedObj != 0 && f.selectedObj != 0x99
	return true
}

func TestCaptureSessionCursorReuseAndPhysicalDimensions(t *testing.T) {
	api := newFakeCaptureAPI(3840, 2160)
	sess := newCaptureSession(api, 0, true)

	// First frame at 4K: physical Width/Height must be 3840x2160 while JPEG is scaled to 1920x1080.
	frame1, err := sess.captureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame1.Width != 3840 || frame1.Height != 2160 {
		t.Fatalf("Frame physical dimensions = %dx%d, want 3840x2160", frame1.Width, frame1.Height)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(frame1.JPEG))
	if err != nil || cfg.Width != 1920 || cfg.Height != 1080 {
		t.Fatalf("encoded JPEG config = %+v, err = %v; want 1920x1080", cfg, err)
	}
	if !api.drawnCursor || !api.drawInSelection || api.drawX != 488 || api.drawY != 292 {
		t.Fatalf("cursor draw = (drawn=%v, inSelection=%v, x=%d, y=%d), want (true, true, 488, 292)",
			api.drawnCursor, api.drawInSelection, api.drawX, api.drawY)
	}
	// Both hbmMask and hbmColor from GetIconInfo must be deleted immediately to avoid GDI leaks.
	if len(api.deletedObjects) != 2 || api.deletedObjects[0] != 0x101 || api.deletedObjects[1] != 0x102 {
		t.Fatalf("deletedObjects after frame 1 = %v, want [0x101, 0x102]", api.deletedObjects)
	}

	// Second frame at same resolution reuses memDC and bitmap without recreating them.
	api.drawnCursor = false
	api.cursorShowing = false
	frame2, err := sess.captureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if api.createdDCs != 1 || api.createdBitmaps != 1 {
		t.Fatalf("GDI resources recreated on unchanged size: createdDCs=%d createdBitmaps=%d", api.createdDCs, api.createdBitmaps)
	}
	if api.drawnCursor {
		t.Fatal("hidden cursor should not be drawn")
	}
	if frame2.Width != 3840 || frame2.Height != 2160 {
		t.Fatalf("frame2 dimensions = %dx%d", frame2.Width, frame2.Height)
	}

	if !bytes.Equal(frame2.JPEG, frame1.JPEG) {
		t.Fatal("unchanged frame should reuse cached JPEG")
	}

	// Changing pixel data triggers a fresh JPEG encode with distinct bytes.
	api.pixelSeed = 200
	frameChanged, err := sess.captureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(frameChanged.JPEG, frame1.JPEG) {
		t.Fatal("changed frame should produce distinct JPEG bytes")
	}

	// Resolution change (to 1920x1080) recreates GDI bitmap/DC cleanly.
	api.w, api.h = 1920, 1080
	frame3, err := sess.captureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame3.Width != 1920 || frame3.Height != 1080 {
		t.Fatalf("frame3 dimensions = %dx%d, want 1920x1080", frame3.Width, frame3.Height)
	}
	if api.createdDCs != 2 || api.createdBitmaps != 2 || api.deletedDCs != 1 {
		t.Fatalf("GDI lifecycle on resize: createdDCs=%d createdBitmaps=%d deletedDCs=%d", api.createdDCs, api.createdBitmaps, api.deletedDCs)
	}

	sess.close()
	if api.deletedDCs != 2 {
		t.Fatalf("close() did not delete memDC: deletedDCs=%d", api.deletedDCs)
	}
}

func TestCaptureSessionSelectsMonitorFromVirtualDesktop(t *testing.T) {
	api := newFakeCaptureAPI(1280, 720)
	api.monitorList = []Display{
		{Name: "right", X: 1920, Y: 0, Width: 1280, Height: 720},
		{Name: "primary", X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true},
		{Name: "left", X: -1280, Y: -100, Width: 1280, Height: 720},
	}
	api.cursorX, api.cursorY = 2000, 50

	// Order is primary, left (x=-1280), right (x=1920).
	sess := newCaptureSession(api, 2, true)
	frame, err := sess.captureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Width != 1280 || frame.Height != 720 || api.bltSrcX != 1920 || api.bltSrcY != 0 {
		t.Fatalf("frame %dx%d blit from (%d,%d), want 1280x720 from (1920,0)", frame.Width, frame.Height, api.bltSrcX, api.bltSrcY)
	}
	if api.drawX != 2000-1920-int(api.hotX) || api.drawY != 50-int(api.hotY) {
		t.Fatalf("cursor drawn at (%d,%d) is not offset by the monitor origin", api.drawX, api.drawY)
	}
	sess.close()

	sess = newCaptureSession(api, 1, true)
	if _, err = sess.captureFrame(); err != nil || api.bltSrcX != -1280 || api.bltSrcY != -100 {
		t.Fatalf("negative-origin blit from (%d,%d), err %v", api.bltSrcX, api.bltSrcY, err)
	}
	sess.close()

	sess = newCaptureSession(api, 3, true)
	if _, err = sess.captureFrame(); !errors.Is(err, ErrUnknownDisplay) {
		t.Fatalf("err = %v, want ErrUnknownDisplay", err)
	}
}

func BenchmarkCapturePipeline1080pOptimized(b *testing.B) {
	const w, h = 1920, 1080
	pixels := make([]byte, w*h*4)
	for i := 0; i < len(pixels); i += 4 {
		pixels[i] = byte(i)
		pixels[i+1] = byte(i >> 8)
		pixels[i+2] = byte(i >> 16)
		pixels[i+3] = 255
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bgraToRGBA(img, pixels, w, h)
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCapturePipeline1080pLegacy(b *testing.B) {
	const w, h = 1920, 1080
	src := make([]byte, w*h*4)
	for i := 0; i < len(src); i += 4 {
		src[i] = byte(i)
		src[i+1] = byte(i >> 8)
		src[i+2] = byte(i >> 16)
		src[i+3] = 255
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pixels := make([]byte, w*h*4)
		copy(pixels, src)
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				s := (y*w + x) * 4
				d := y*img.Stride + x*4
				copy(img.Pix[d:d+4], []byte{pixels[s+2], pixels[s+1], pixels[s], 255})
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCaptureSessionWithoutCursorLeavesPixelsUntouched(t *testing.T) {
	api := newFakeCaptureAPI(1920, 1080)
	sess := newCaptureSession(api, 0, false)
	defer sess.close()
	if _, err := sess.captureFrame(); err != nil {
		t.Fatal(err)
	}
	if api.drawnCursor || len(api.deletedObjects) != 0 {
		t.Fatalf("cursor-less capture touched the cursor: drawn=%v deleted=%v", api.drawnCursor, api.deletedObjects)
	}
}

func TestCaptureLoopRetriesTransientErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	capture := func() (Frame, error) {
		calls++
		if calls <= 3 {
			return Frame{}, errors.New("desktop locked")
		}
		return Frame{JPEG: []byte("ok"), Width: 1, Height: 1}, nil
	}
	frames := make(chan Frame)
	done := make(chan struct{})
	go func() { defer close(done); captureLoop(ctx, frames, capture, time.Millisecond, time.Millisecond) }()
	select {
	case f := <-frames:
		if string(f.JPEG) != "ok" {
			t.Fatalf("frame = %q", f.JPEG)
		}
	case <-done:
		t.Fatal("capture loop ended on a transient error")
	case <-time.After(2 * time.Second):
		t.Fatal("no frame after transient errors")
	}
	cancel()
	<-done
}
