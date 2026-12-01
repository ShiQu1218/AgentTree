//go:build windows

package screen

import (
	"bytes"
	"image/png"
	"os"
	"testing"
	"unsafe"
)

type fakeCursorAPI struct {
	w, h            int
	ci              cursorInfo
	ii              iconInfo
	maskRows        int
	colorPx, maskPx []byte
	deleted         []uintptr
}

func (f *fakeCursorAPI) getSystemMetrics(i int) int {
	if i == 0 {
		return f.w
	}
	return f.h
}
func (f *fakeCursorAPI) getDC(uintptr) uintptr  { return 1 }
func (f *fakeCursorAPI) releaseDC(_, _ uintptr) {}
func (f *fakeCursorAPI) deleteObject(o uintptr) { f.deleted = append(f.deleted, o) }
func (f *fakeCursorAPI) getCursorInfo(ci *cursorInfo) bool {
	*ci = f.ci
	return true
}
func (f *fakeCursorAPI) getIconInfo(_ uintptr, ii *iconInfo) bool {
	*ii = f.ii
	return true
}
func (f *fakeCursorAPI) getDIBits(_, bmp uintptr, _, lines int, pixels *byte, info *bitmapInfo) int {
	src := f.maskPx
	if bmp == f.ii.HbmColor && bmp != 0 {
		src = f.colorPx
	}
	if pixels == nil { // size query
		info.Width = int32(f.w)
		info.Height = int32(len(src) / 4 / f.w)
		return 1
	}
	copy(unsafe.Slice(pixels, lines*int(info.Width)*4), src)
	return lines
}

func TestWinCursorSampleNormalizesAndReportsVisibility(t *testing.T) {
	api := &fakeCursorAPI{w: 1000, h: 500, ci: cursorInfo{Flags: cursorShowing, HCursor: 7, ScreenPos: point{X: 250, Y: 125}}}
	b := winCursorBackend{api: api}
	s, ok := b.sample()
	if !ok || s.Handle != 7 || s.X != 0.25 || s.Y != 0.25 || !s.Visible {
		t.Fatalf("sample = %+v ok=%v", s, ok)
	}
	api.ci.Flags = 0
	if s, _ := b.sample(); s.Visible {
		t.Fatal("hidden cursor reported visible")
	}
	api.ci.ScreenPos = point{X: -50, Y: 9999}
	api.ci.Flags = cursorShowing
	if s, _ := b.sample(); s.X != 0 || s.Y != 1 {
		t.Fatalf("off-screen position not clamped: %+v", s)
	}
}

func TestWinCursorShapeColorCursorFreesGDIObjects(t *testing.T) {
	api := &fakeCursorAPI{w: 2, h: 2, ii: iconInfo{XHotspot: 1, YHotspot: 0, HbmMask: 0x11, HbmColor: 0x12}}
	api.colorPx = bgra(2, 2, func(x, y int) [4]byte { return [4]byte{0, 0, 255, 255} }) // opaque red
	api.maskPx = make([]byte, 2*2*4)
	shape, err := winCursorBackend{api: api}.shape(5)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(shape.PNG))
	if err != nil || img.Bounds().Dx() != 2 || shape.HotX != 1 || shape.Width != 2 || shape.Height != 2 {
		t.Fatalf("shape %+v, decode err %v", shape, err)
	}
	if r, g, bl, a := img.At(0, 0).RGBA(); r>>8 != 255 || g != 0 || bl != 0 || a>>8 != 255 {
		t.Fatalf("pixel = %d %d %d %d", r, g, bl, a)
	}
	if len(api.deleted) != 2 {
		t.Fatalf("GDI objects freed = %v, want mask and color", api.deleted)
	}
}

func TestWinCursorShapeMonochromeUsesStackedMask(t *testing.T) {
	// 2x1 monochrome cursor: the mask bitmap is 2 wide and 2 tall (AND row, XOR row).
	api := &fakeCursorAPI{w: 2, h: 2, ii: iconInfo{HbmMask: 0x21}}
	api.maskPx = bgra(2, 2, func(x, y int) [4]byte {
		if (y == 0 && x == 1) || (y == 1 && x == 0) { // pixel 0: AND=0 XOR=1 white; pixel 1: AND=1 XOR=0 transparent
			return [4]byte{255, 255, 255, 0}
		}
		return [4]byte{}
	})
	shape, err := winCursorBackend{api: api}.shape(5)
	if err != nil || shape.Width != 2 || shape.Height != 1 {
		t.Fatalf("shape %+v err %v", shape, err)
	}
	img, _ := png.Decode(bytes.NewReader(shape.PNG))
	if r, _, _, a := img.At(0, 0).RGBA(); r>>8 != 255 || a>>8 != 255 {
		t.Fatalf("white pixel wrong: %v", img.At(0, 0))
	}
	if _, _, _, a := img.At(1, 0).RGBA(); a != 0 {
		t.Fatal("transparent pixel is opaque")
	}
	if len(api.deleted) != 1 || api.deleted[0] != 0x21 {
		t.Fatalf("freed %v", api.deleted)
	}
}

// Opt-in check against the live desktop: writes the current cursor to the path in AGENTTREE_CURSOR_PNG.
func TestLiveCursorShape(t *testing.T) {
	out := os.Getenv("AGENTTREE_CURSOR_PNG")
	if out == "" {
		t.Skip("set AGENTTREE_CURSOR_PNG to dump the live cursor")
	}
	b := newCursorBackend()
	defer b.begin()()
	s, ok := b.sample()
	if !ok || s.Handle == 0 {
		t.Fatalf("no cursor: %+v", s)
	}
	shape, err := b.shape(s.Handle)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sample=%+v shape=%dx%d hot=(%d,%d) png=%dB", s, shape.Width, shape.Height, shape.HotX, shape.HotY, len(shape.PNG))
	if err := os.WriteFile(out, shape.PNG, 0o600); err != nil {
		t.Fatal(err)
	}
}
