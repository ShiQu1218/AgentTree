package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"time"
)

const (
	// ScreenshotMaxEdge is the longest edge, in pixels, of a screenshot returned to an agent.
	ScreenshotMaxEdge = 1280

	screenshotJPEGQuality = 80
	screenshotTimeout     = 10 * time.Second
)

// ErrScreenViewDisabled is returned when the owner has switched screen view off.
var ErrScreenViewDisabled = errors.New("Screen view is disabled on this computer.")

// ErrToolsUnavailable is returned by the agent screen tools on platforms without screen support. It unwraps to
// ErrUnavailable so existing errors.Is checks keep working.
var ErrToolsUnavailable error = toolsUnavailableError{}

type toolsUnavailableError struct{}

func (toolsUnavailableError) Error() string {
	return "Screen tools are not available on this computer."
}
func (toolsUnavailableError) Unwrap() error { return ErrUnavailable }

// toolAvailability maps the manager's support and screen-view switches onto the errors agents see.
func toolAvailability(supported, allowed bool) error {
	if !supported {
		return ErrToolsUnavailable
	}
	if !allowed {
		return ErrScreenViewDisabled
	}
	return nil
}

// Screenshot captures one frame of the primary monitor and returns it as a JPEG whose longest edge is at most
// maxEdge pixels (never upscaled). width and height describe the returned image. It records the physical desktop
// size so later input calls can map coordinates back to the screen.
func (m *Manager) Screenshot(ctx context.Context, maxEdge int) (jpegData []byte, width, height int, err error) {
	if maxEdge <= 0 {
		maxEdge = ScreenshotMaxEdge
	}
	m.mu.Lock()
	supported, allowed := m.supported, m.allowed
	captureFrames, capture := m.captureFrames, m.capture
	if m.screenshotFrames != nil {
		captureFrames = m.screenshotFrames
	}
	fw, fh := m.sizes[0].width, m.sizes[0].height
	m.mu.Unlock()
	if err := toolAvailability(supported, allowed); err != nil {
		return nil, 0, 0, err
	}

	ctx, cancel := context.WithTimeout(ctx, screenshotTimeout)
	defer cancel()
	frame, err := firstFrame(ctx, captureFrames, capture, fw, fh)
	if err != nil {
		return nil, 0, 0, err
	}
	img, err := jpeg.Decode(bytes.NewReader(frame.JPEG))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode screenshot: %w", err)
	}
	bounds := img.Bounds()
	physicalW, physicalH := frame.Width, frame.Height
	if physicalW <= 0 || physicalH <= 0 {
		physicalW, physicalH = bounds.Dx(), bounds.Dy()
	}
	m.SetDesktopSize(physicalW, physicalH)

	outW, outH := scaleDimensions(bounds.Dx(), bounds.Dy(), maxEdge)
	m.recordScreenshotSize(physicalW, physicalH, outW, outH)
	if outW == bounds.Dx() && outH == bounds.Dy() {
		return frame.JPEG, outW, outH, nil
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, resizeBox(img, outW, outH), &jpeg.Options{Quality: screenshotJPEGQuality}); err != nil {
		return nil, 0, 0, fmt.Errorf("encode screenshot: %w", err)
	}
	return buf.Bytes(), outW, outH, nil
}

// recordScreenshotSize remembers the physical desktop size an agent's screenshot pixels refer to.
func (m *Manager) recordScreenshotSize(physW, physH, shotW, shotH int) {
	m.mu.Lock()
	m.shotWidth, m.shotHeight = physW, physH
	m.returnedWidth, m.returnedHeight = shotW, shotH
	m.mu.Unlock()
}

func (m *Manager) returnedSize() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.returnedWidth, m.returnedHeight
}

func (m *Manager) screenshotSize() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shotWidth, m.shotHeight
}

// firstFrame starts a capture, takes its first frame, then stops and drains the capture.
func firstFrame(ctx context.Context, captureFrames FrameCapturer, capture Capturer, fw, fh int) (Frame, error) {
	capCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var frames <-chan Frame
	if captureFrames != nil {
		frames = captureFrames(capCtx)
	} else {
		frames = wrapByteCapturer(capCtx, capture, fw, fh)
	}
	defer func() {
		cancel()
		// Drain in the background so a capturer that is slow to close cannot hold up the caller.
		go func() {
			for range frames {
			}
		}()
	}()
	select {
	case frame, ok := <-frames:
		if !ok || len(frame.JPEG) == 0 {
			return Frame{}, errors.New("screen capture produced no frame")
		}
		return frame, nil
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	}
}

// resizeBox downscales src to w x h by averaging every source pixel that falls into each destination pixel (a box
// filter), so one-pixel strokes such as text stay visible. It writes straight into the RGBA pixel buffer.
func resizeBox(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	srcW, srcH := b.Dx(), b.Dy()
	read := pixelReader(src)
	for y := 0; y < h; y++ {
		y0, y1 := y*srcH/h, (y+1)*srcH/h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0, x1 := x*srcW/w, (x+1)*srcW/w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sumR, sumG, sumB, sumA uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					r, g, bl, a := read(b.Min.X+sx, b.Min.Y+sy)
					sumR, sumG, sumB, sumA = sumR+uint32(r), sumG+uint32(g), sumB+uint32(bl), sumA+uint32(a)
				}
			}
			n := uint32((y1 - y0) * (x1 - x0))
			o := dst.PixOffset(x, y)
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8((sumR+n/2)/n), uint8((sumG+n/2)/n), uint8((sumB+n/2)/n), uint8((sumA+n/2)/n)
		}
	}
	return dst
}

// pixelReader returns an allocation-free accessor for 8-bit non-premultiplied-equivalent samples of src.
func pixelReader(src image.Image) func(x, y int) (r, g, b, a uint8) {
	switch img := src.(type) {
	case *image.RGBA:
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			o := img.PixOffset(x, y)
			return img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3]
		}
	case *image.YCbCr:
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			yi, ci := img.YOffset(x, y), img.COffset(x, y)
			r, g, b := color.YCbCrToRGB(img.Y[yi], img.Cb[ci], img.Cr[ci])
			return r, g, b, 255
		}
	}
	return func(x, y int) (uint8, uint8, uint8, uint8) {
		r, g, b, a := src.At(x, y).RGBA()
		return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)
	}
}
