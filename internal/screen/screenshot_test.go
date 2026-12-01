package screen

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"
)

func solidJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := color.RGBA{R: 200, G: 60, B: 30, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeSingleFrameCapture yields one frame and then waits for cancellation, like a live capturer.
func fakeSingleFrameCapture(frame Frame) FrameCapturer {
	return func(ctx context.Context) <-chan Frame {
		out := make(chan Frame)
		go func() {
			defer close(out)
			select {
			case out <- frame:
			case <-ctx.Done():
				return
			}
			<-ctx.Done()
		}()
		return out
	}
}

func newScreenshotManager(t *testing.T, w, h int) (*Manager, Frame) {
	t.Helper()
	frame := Frame{JPEG: solidJPEG(t, w, h), Width: w, Height: h}
	m := newBareManager(t)
	m.SetNative(fakeSingleFrameCapture(frame), nil)
	return m, frame
}

func newBareManager(t *testing.T) *Manager {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, err := New(ctx, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestScreenshotScalesToMaxEdge(t *testing.T) {
	m, _ := newScreenshotManager(t, 1920, 1080)

	data, w, h, err := m.Screenshot(context.Background(), ScreenshotMaxEdge)
	if err != nil {
		t.Fatal(err)
	}
	if w != 1280 || h != 720 {
		t.Fatalf("size = %dx%d, want 1280x720", w, h)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 1280 || cfg.Height != 720 {
		t.Fatalf("decoded size = %dx%d, want 1280x720", cfg.Width, cfg.Height)
	}
	if cw, ch := m.currentSize(); cw != 1920 || ch != 1080 {
		t.Fatalf("desktop size = %dx%d, want 1920x1080", cw, ch)
	}
	if sw, sh := m.screenshotSize(); sw != 1920 || sh != 1080 {
		t.Fatalf("recorded screenshot size = %dx%d, want 1920x1080", sw, sh)
	}
}

func TestScreenshotDoesNotUpscale(t *testing.T) {
	m, frame := newScreenshotManager(t, 800, 600)

	data, w, h, err := m.Screenshot(context.Background(), ScreenshotMaxEdge)
	if err != nil {
		t.Fatal(err)
	}
	if w != 800 || h != 600 {
		t.Fatalf("size = %dx%d, want 800x600", w, h)
	}
	if !bytes.Equal(data, frame.JPEG) {
		t.Fatal("unscaled screenshot should reuse the original JPEG bytes")
	}
	if cw, ch := m.currentSize(); cw != 800 || ch != 600 {
		t.Fatalf("desktop size = %dx%d, want 800x600", cw, ch)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 800 || cfg.Height != 600 {
		t.Fatalf("decoded size = %dx%d, want 800x600", cfg.Width, cfg.Height)
	}
}

func TestScreenshotRespectsViewSwitch(t *testing.T) {
	m, _ := newScreenshotManager(t, 800, 600)
	if err := m.SetAllowed(false); err != nil {
		t.Fatal(err)
	}

	_, _, _, err := m.Screenshot(context.Background(), ScreenshotMaxEdge)
	if !errors.Is(err, ErrScreenViewDisabled) {
		t.Fatalf("err = %v, want ErrScreenViewDisabled", err)
	}
}

func TestScreenshotCapturerClosesWithoutFrame(t *testing.T) {
	m := newBareManager(t)
	m.SetNative(func(context.Context) <-chan Frame {
		out := make(chan Frame)
		close(out)
		return out
	}, nil)

	data, _, _, err := m.Screenshot(context.Background(), ScreenshotMaxEdge)
	if err == nil {
		t.Fatal("expected an error when the capturer yields no frame")
	}
	if data != nil {
		t.Fatalf("expected no data, got %d bytes", len(data))
	}
}

func TestScreenshotHonoursContextWhenCapturerNeverYields(t *testing.T) {
	m := newBareManager(t)
	m.SetNative(func(ctx context.Context) <-chan Frame {
		out := make(chan Frame)
		go func() {
			defer close(out)
			<-ctx.Done()
		}()
		return out
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, _, err := m.Screenshot(ctx, ScreenshotMaxEdge)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Screenshot took %v, want under 1s", elapsed)
	}
}

func TestScreenshotUnsupported(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, err := New(ctx, t.TempDir(), false, nil)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = m.Screenshot(context.Background(), ScreenshotMaxEdge)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if err.Error() != "Screen tools are not available on this computer." {
		t.Fatalf("err text = %q", err.Error())
	}
}

func TestScreenshotRecordsReturnedSize(t *testing.T) {
	// The capturer already downscaled a 3024x1964 desktop to 1920x1246; Screenshot scales that to 1280x830.
	frame := Frame{JPEG: solidJPEG(t, 1920, 1246), Width: 3024, Height: 1964}
	m := newBareManager(t)
	m.SetNative(fakeSingleFrameCapture(frame), nil)

	_, w, h, err := m.Screenshot(context.Background(), ScreenshotMaxEdge)
	if err != nil {
		t.Fatal(err)
	}
	if w != 1280 || h != 830 {
		t.Fatalf("size = %dx%d, want 1280x830", w, h)
	}
	if rw, rh := m.returnedSize(); rw != w || rh != h {
		t.Fatalf("recorded returned size = %dx%d, want %dx%d", rw, rh, w, h)
	}
	if sw, sh := m.screenshotSize(); sw != 3024 || sh != 1964 {
		t.Fatalf("recorded physical size = %dx%d, want 3024x1964", sw, sh)
	}
}

func lineImage(w, h, lineX int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for y := 0; y < h; y++ {
		img.SetRGBA(lineX, y, color.RGBA{A: 255})
	}
	return img
}

func TestResizeKeepsThinLinesVisible(t *testing.T) {
	// 1920 -> 1280 samples every 1.5 source pixels; nearest-neighbour can skip a 1px line entirely.
	for lineX := 900; lineX < 906; lineX++ {
		out := resizeBox(lineImage(1920, 1080, lineX), 1280, 720)
		if out.Bounds().Dx() != 1280 || out.Bounds().Dy() != 720 {
			t.Fatalf("size = %v", out.Bounds())
		}
		darkest := 255
		for x := lineX*2/3 - 2; x <= lineX*2/3+2; x++ {
			if v := int(out.RGBAAt(x, 360).R); v < darkest {
				darkest = v
			}
		}
		if darkest >= 200 {
			t.Fatalf("line at x=%d vanished: darkest pixel = %d", lineX, darkest)
		}
	}
}

func TestResizeBoxAveragesBlocks(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := 0; x < 4; x++ {
		for y := 0; y < 2; y++ {
			v := uint8(0)
			if x%2 == 1 {
				v = 200
			}
			src.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	out := resizeBox(src, 2, 1)
	for x := 0; x < 2; x++ {
		if got := out.RGBAAt(x, 0); got.R != 100 || got.A != 255 {
			t.Fatalf("pixel %d = %+v, want R=100 A=255", x, got)
		}
	}
}

func TestScreenshotUsesCursorCapturerNotTheLiveStreamOne(t *testing.T) {
	m, frame := newScreenshotManager(t, 64, 32)
	m.SetNative(func(context.Context) <-chan Frame {
		t.Error("screenshot used the cursor-less stream capturer")
		out := make(chan Frame)
		close(out)
		return out
	}, nil)
	m.screenshotFrames = fakeSingleFrameCapture(frame)
	if _, w, h, err := m.Screenshot(context.Background(), 0); err != nil || w != 64 || h != 32 {
		t.Fatalf("Screenshot = %dx%d, %v", w, h, err)
	}
}
