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

// Capture owns its GDI resources on a single OS thread and never writes frames to disk.
func Capture(ctx context.Context) <-chan []byte {
	frames := make(chan []byte)
	go func() {
		defer close(frames)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// Per-thread DPI awareness avoids changing the daemon's process-wide UI policy.
		old := call(user, "SetThreadDpiAwarenessContext", ^uintptr(3))
		if old != 0 {
			defer call(user, "SetThreadDpiAwarenessContext", old)
		}
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			frame, err := capture()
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

// shortcut: capture only the primary monitor; add selection when multiple-monitor viewing is requested.
type bitmapInfo struct {
	Size                   uint32
	Width, Height          int32
	Planes, Bits           uint16
	Compression, ImageSize uint32
	X, Y                   int32
	Used, Important        uint32
}

func capture() ([]byte, error) {
	w := int(call(user, "GetSystemMetrics", 0))
	h := int(call(user, "GetSystemMetrics", 1))
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("no primary monitor: %dx%d", w, h)
	}
	dc := call(user, "GetDC", 0)
	if dc == 0 {
		return nil, fmt.Errorf("GetDC failed")
	}
	defer call(user, "ReleaseDC", 0, dc)
	mem := call(gdi, "CreateCompatibleDC", dc)
	if mem == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer call(gdi, "DeleteDC", mem)
	bitmap := call(gdi, "CreateCompatibleBitmap", dc, uintptr(w), uintptr(h))
	if bitmap == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer call(gdi, "DeleteObject", bitmap)
	old := call(gdi, "SelectObject", mem, bitmap)
	if old == 0 || old == ^uintptr(0) {
		return nil, fmt.Errorf("SelectObject failed")
	}
	ok := call(gdi, "BitBlt", mem, 0, 0, uintptr(w), uintptr(h), dc, 0, 0, 0x00cc0020|0x40000000)
	call(gdi, "SelectObject", mem, old)
	if ok == 0 {
		return nil, fmt.Errorf("BitBlt failed")
	}
	info := bitmapInfo{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, Bits: 32}
	pixels := make([]byte, w*h*4)
	lines, _, _ := gdi.NewProc("GetDIBits").Call(dc, bitmap, 0, uintptr(h), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&info)), 0)
	if lines != uintptr(h) {
		return nil, fmt.Errorf("GetDIBits failed")
	}
	w2, h2 := w, h
	if w > 1920 || h > 1920 {
		if w >= h {
			w2, h2 = 1920, h*1920/w
		} else {
			w2, h2 = w*1920/h, 1920
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w2, h2))
	// shortcut: nearest-neighbor scaling can lose fine text; upgrade sampling if readability suffers.
	for y := 0; y < h2; y++ {
		for x := 0; x < w2; x++ {
			s := ((y*h/h2)*w + x*w/w2) * 4
			d := y*img.Stride + x*4
			copy(img.Pix[d:d+4], []byte{pixels[s+2], pixels[s+1], pixels[s], 255})
		}
	}
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60})
	return buf.Bytes(), err
}
