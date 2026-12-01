package screen

import (
	"errors"
	"image"
	"math"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"
)

type fakeDesktopBackend struct {
	dpiContexts    []uintptr
	width, height  int
	monitors       []Display
	inputs         [][]winInput
	failSendAtCall int
	sendCallCount  int

	createWinErr     error
	clipboardHWND    uintptr
	createdHWNDs     []uintptr
	destroyedHWNDs   []uintptr
	pumpedHWNDs      []uintptr
	openedHWNDs      []uintptr
	activeClipOwner  uintptr
	openErr          error
	closeCalled      int
	emptyCalled      int
	emptyErr         error
	formatAvailable  bool
	clipData         []uint16
	rawClipWords     int
	getDataErr       error
	setDataErr       error
	allocErr         error
	lockErr          error
	freedHandles     []uintptr
	allocatedBuffers map[uintptr][]uint16
	nextHandle       uintptr
	currentClipHMem  uintptr
}

func newFakeDesktopBackend(w, h int) *fakeDesktopBackend {
	return &fakeDesktopBackend{
		width:            w,
		height:           h,
		clipboardHWND:    0x7001,
		formatAvailable:  true,
		allocatedBuffers: make(map[uintptr][]uint16),
		nextHandle:       0x1000,
	}
}

func (f *fakeDesktopBackend) setThreadDpiAwareness(ctx uintptr) uintptr {
	f.dpiContexts = append(f.dpiContexts, ctx)
	return 0x1234
}

func (f *fakeDesktopBackend) createClipboardWindow() (uintptr, error) {
	if f.createWinErr != nil {
		return 0, f.createWinErr
	}
	if f.clipboardHWND == 0 {
		return 0, nil
	}
	f.createdHWNDs = append(f.createdHWNDs, f.clipboardHWND)
	return f.clipboardHWND, nil
}

func (f *fakeDesktopBackend) destroyClipboardWindow(hwnd uintptr) {
	f.destroyedHWNDs = append(f.destroyedHWNDs, hwnd)
}

func (f *fakeDesktopBackend) pumpMessages(hwnd uintptr) {
	f.pumpedHWNDs = append(f.pumpedHWNDs, hwnd)
}

func (f *fakeDesktopBackend) displays() []Display {
	if f.monitors != nil {
		return f.monitors
	}
	return []Display{{Name: "primary", Width: f.width, Height: f.height, Primary: true}}
}

func (f *fakeDesktopBackend) sendInputs(inputs []winInput) error {
	f.sendCallCount++
	if f.failSendAtCall > 0 && f.sendCallCount == f.failSendAtCall {
		return errors.New("simulated SendInput failure")
	}
	cp := make([]winInput, len(inputs))
	copy(cp, inputs)
	f.inputs = append(f.inputs, cp)
	return nil
}

func (f *fakeDesktopBackend) openClipboard(hwnd uintptr) error {
	f.openedHWNDs = append(f.openedHWNDs, hwnd)
	if f.openErr != nil {
		return f.openErr
	}
	if hwnd == 0 {
		return errors.New("OpenClipboard requires a non-null owner HWND")
	}
	f.activeClipOwner = hwnd
	return nil
}

func (f *fakeDesktopBackend) closeClipboard() error {
	f.closeCalled++
	f.activeClipOwner = 0
	return nil
}

func (f *fakeDesktopBackend) emptyClipboard() error {
	f.emptyCalled++
	if f.emptyErr != nil {
		return f.emptyErr
	}
	if f.activeClipOwner == 0 {
		return errors.New("EmptyClipboard sets NULL owner when OpenClipboard(NULL) was used")
	}
	f.clipData = nil
	f.currentClipHMem = 0
	return nil
}

func (f *fakeDesktopBackend) isFormatAvailable(format uint32) bool {
	return format == cfUnicodeText && f.formatAvailable
}

func (f *fakeDesktopBackend) getClipboardData(format uint32) (uintptr, error) {
	if f.getDataErr != nil {
		return 0, f.getDataErr
	}
	if f.currentClipHMem != 0 {
		return f.currentClipHMem, nil
	}
	if f.clipData != nil {
		h := f.nextHandle
		f.nextHandle += 0x10
		cp := make([]uint16, len(f.clipData))
		copy(cp, f.clipData)
		f.allocatedBuffers[h] = cp
		f.currentClipHMem = h
		return h, nil
	}
	return 0, errors.New("no clipboard data")
}

func (f *fakeDesktopBackend) setClipboardData(format uint32, hMem uintptr) error {
	if f.setDataErr != nil {
		return f.setDataErr
	}
	if f.activeClipOwner == 0 {
		return errors.New("SetClipboardData fails when clipboard owner is NULL")
	}
	buf, ok := f.allocatedBuffers[hMem]
	if !ok {
		return errors.New("invalid hMem")
	}
	cp := make([]uint16, len(buf))
	copy(cp, buf)
	f.clipData = cp
	f.currentClipHMem = hMem
	f.formatAvailable = true
	return nil
}

func (f *fakeDesktopBackend) globalAlloc(flags uint32, size uintptr) (uintptr, error) {
	if f.allocErr != nil {
		return 0, f.allocErr
	}
	h := f.nextHandle
	f.nextHandle += 0x10
	words := int((size + 1) / 2)
	if words < 1 {
		words = 1
	}
	f.allocatedBuffers[h] = make([]uint16, words)
	return h, nil
}

func (f *fakeDesktopBackend) globalFree(hMem uintptr) {
	f.freedHandles = append(f.freedHandles, hMem)
	delete(f.allocatedBuffers, hMem)
}

func (f *fakeDesktopBackend) globalLock(hMem uintptr) (unsafe.Pointer, error) {
	if f.lockErr != nil {
		return nil, f.lockErr
	}
	buf, ok := f.allocatedBuffers[hMem]
	if !ok || len(buf) == 0 {
		return nil, errors.New("unallocated handle")
	}
	return unsafe.Pointer(&buf[0]), nil
}

func (f *fakeDesktopBackend) globalUnlock(hMem uintptr) {}

func (f *fakeDesktopBackend) globalSize(hMem uintptr) uintptr {
	if f.rawClipWords > 0 {
		return uintptr(f.rawClipWords * 2)
	}
	buf, ok := f.allocatedBuffers[hMem]
	if !ok {
		return 0
	}
	return uintptr(len(buf) * 2)
}

func TestWinInputStructLayout(t *testing.T) {
	ptrSize := unsafe.Sizeof(uintptr(0))
	gotSize := unsafe.Sizeof(winInput{})
	if ptrSize == 8 && gotSize != 40 {
		t.Fatalf("64-bit winInput size = %d, want 40", gotSize)
	}
	if ptrSize == 4 && gotSize != 28 {
		t.Fatalf("32-bit winInput size = %d, want 28", gotSize)
	}
	k := newKeyWinInput(0x41, 0x1E, keyEventExtendedKey|keyEventKeyUp)
	if k.inputType != inputKeyboard {
		t.Fatalf("inputType = %d, want %d", k.inputType, inputKeyboard)
	}
	kb := k.asKeybd()
	if kb.wVk != 0x41 || kb.wScan != 0x1E || kb.dwFlags != (keyEventExtendedKey|keyEventKeyUp) {
		t.Fatalf("decoded keybdInput = %+v", kb)
	}
}

func TestValidateInput(t *testing.T) {
	validCases := []Input{
		{Type: "pointer", Kind: "move", X: 0, Y: 1, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "down", X: 0.5, Y: 0.5, Button: 0, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "up", X: 0.25, Y: 0.75, Button: 2, Width: 3840, Height: 2160},
		{Type: "wheel", X: 0.5, Y: 0.5, DX: -40, DY: 120, Width: 1920, Height: 1080},
		{Type: "key", Code: "KeyA", Down: true},
		{Type: "key", Code: "ShiftLeft", Down: true},
		{Type: "key", Code: "ControlRight", Down: false},
		{Type: "key", Code: "MetaLeft", Down: true},
		{Type: "key", Code: "NumpadEnter", Down: true},
		{Type: "text", Text: "臺灣遠端桌面 😀"},
		{Type: "text", Text: strings.Repeat("a", maxTextBytes)},
	}
	for i, tc := range validCases {
		if err := ValidateInput(tc); err != nil {
			t.Errorf("valid case %d (%+v) failed: %v", i, tc, err)
		}
	}

	invalidCases := []Input{
		{},
		{Type: "unknown"},
		{Type: "pointer", Kind: "click", X: 0.5, Y: 0.5, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: -0.01, Y: 0.5, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: 1.01, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: math.NaN(), Y: 0.5, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: math.Inf(1), Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: 0.5, Button: 1, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "down", X: 0.5, Y: 0.5, Button: 5, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "down", X: 0.5, Y: 0.5, Button: -1, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: 0.5, Width: 0, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: 0.5, Width: 50000, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: 0.5, Width: 1920, Height: 1080, Code: "KeyA"},
		{Type: "wheel", X: 0.5, Y: 0.5, DX: math.NaN(), DY: 10, Width: 1920, Height: 1080},
		{Type: "wheel", X: 0.5, Y: 0.5, DX: 0, DY: math.Inf(-1), Width: 1920, Height: 1080},
		{Type: "wheel", X: 0.5, Y: 0.5, DX: 2e6, DY: 0, Width: 1920, Height: 1080},
		{Type: "wheel", X: 0.5, Y: 0.5, DX: 10, DY: 10, Width: 0, Height: 1080},
		{Type: "wheel", X: 0.5, Y: 0.5, DX: 10, DY: 10, Width: 1920, Height: 1080, Kind: "move"},
		{Type: "key", Code: ""},
		{Type: "key", Code: "InvalidKey"},
		{Type: "key", Code: "KeyA", Width: 1920},
		{Type: "key", Code: "KeyA", Text: "a"},
		{Type: "text", Text: ""},
		{Type: "text", Text: "hello\x00world"},
		{Type: "text", Text: string([]byte{0xff, 0xfe})},
		{Type: "text", Text: strings.Repeat("a", maxTextBytes+1)},
		{Type: "text", Text: "hello", Down: true},
	}
	for i, tc := range invalidCases {
		if err := ValidateInput(tc); err == nil {
			t.Errorf("invalid case %d (%+v) unexpectedly succeeded", i, tc)
		}
	}
}

func TestPointerMappingAndDimensionChangeRelease(t *testing.T) {
	// Test across 100%, 125%, 150%, 200% DPI physical dimensions.
	resolutions := [][2]int{{1920, 1080}, {2400, 1350}, {2880, 1620}, {3840, 2160}}
	for _, res := range resolutions {
		b := newFakeDesktopBackend(res[0], res[1])
		s := newDesktopState(b)
		if err := s.apply(Input{Type: "pointer", Kind: "down", X: 0.5, Y: 1.0, Button: 0, Width: res[0], Height: res[1]}); err != nil {
			t.Fatalf("res %v pointer down failed: %v", res, err)
		}
		if len(b.inputs) != 1 || len(b.inputs[0]) != 1 {
			t.Fatalf("unexpected inputs: %+v", b.inputs)
		}
		mi := b.inputs[0][0].mi
		if mi.dx != 32768 || mi.dy != 65535 || mi.dwFlags != (mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk|mouseEventLeftDown) {
			t.Fatalf("res %v mouseInput = %+v", res, mi)
		}
	}

	// Verify dimension mismatch rejects input and releases held keys & buttons.
	b := newFakeDesktopBackend(1920, 1080)
	s := newDesktopState(b)
	if err := s.apply(Input{Type: "key", Code: "ShiftLeft", Down: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.apply(Input{Type: "pointer", Kind: "down", X: 0.2, Y: 0.2, Button: 2, Width: 1920, Height: 1080}); err != nil {
		t.Fatal(err)
	}
	b.inputs = nil

	// Client sends outdated dimensions (e.g., 1280x720 while monitor is 1920x1080).
	if err := s.apply(Input{Type: "pointer", Kind: "move", X: 0.5, Y: 0.5, Width: 1280, Height: 720}); err == nil {
		t.Fatal("expected dimension mismatch error")
	}
	if len(s.heldKeys) != 0 || s.heldButtons[2] {
		t.Fatalf("held state not cleared on dimension mismatch: keys=%v buttons=%v", s.heldKeys, s.heldButtons)
	}
	if len(b.inputs) != 1 || len(b.inputs[0]) != 2 {
		t.Fatalf("expected release batch of 2 events (right button up + ShiftLeft up), got %+v", b.inputs)
	}
}

func TestWheelSubDetentAccumulationAndClamping(t *testing.T) {
	b := newFakeDesktopBackend(1920, 1080)
	s := newDesktopState(b)

	// Two sub-detent events of DY=50 (total 100 < 120): only cursor move should be emitted.
	for i := 0; i < 2; i++ {
		if err := s.apply(Input{Type: "wheel", X: 0.5, Y: 0.5, DY: 50, Width: 1920, Height: 1080}); err != nil {
			t.Fatal(err)
		}
		last := b.inputs[len(b.inputs)-1]
		if len(last) != 1 || last[0].mi.dwFlags != (mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk) {
			t.Fatalf("step %d unexpected wheel emission: %+v", i, last)
		}
	}

	// Third DY=50 reaches 150 -> emits 1 detent (-120 in Win32 for downward scroll) and retains 30.
	if err := s.apply(Input{Type: "wheel", X: 0.5, Y: 0.5, DY: 50, Width: 1920, Height: 1080}); err != nil {
		t.Fatal(err)
	}
	last := b.inputs[len(b.inputs)-1]
	if len(last) != 2 || last[1].mi.dwFlags != (mouseEventWheel|mouseEventAbsolute|mouseEventVirtualDesk) || int32(last[1].mi.mouseData) != -120 {
		t.Fatalf("expected -120 wheel event, got %+v", last)
	}
	if s.wheelAccumY != 30 {
		t.Fatalf("wheelAccumY = %v, want 30", s.wheelAccumY)
	}

	// Huge single wheel delta is clamped to maxWheelDeltaPerStep (1200 = 10 detents).
	s.wheelAccumY = 0
	if err := s.apply(Input{Type: "wheel", X: 0.5, Y: 0.5, DY: 9600, DX: -240, Width: 1920, Height: 1080}); err != nil {
		t.Fatal(err)
	}
	last = b.inputs[len(b.inputs)-1]
	if len(last) != 3 {
		t.Fatalf("expected move + vertical wheel + horizontal wheel, got %+v", last)
	}
	if int32(last[1].mi.mouseData) != -1200 {
		t.Fatalf("clamped vertical wheel mouseData = %d, want -1200", int32(last[1].mi.mouseData))
	}
	if int32(last[2].mi.mouseData) != -240 || last[2].mi.dwFlags != (mouseEventHWheel|mouseEventAbsolute|mouseEventVirtualDesk) {
		t.Fatalf("horizontal wheel = %+v", last[2].mi)
	}
}

func TestKeysModifiersReleaseOrderAndSendInputFailure(t *testing.T) {
	b := newFakeDesktopBackend(1920, 1080)
	s := newDesktopState(b)

	// Press ControlRight (extended modifier), ShiftLeft (modifier), KeyC (normal key) twice (auto-repeat).
	for _, in := range []Input{
		{Type: "key", Code: "ControlRight", Down: true},
		{Type: "key", Code: "ShiftLeft", Down: true},
		{Type: "key", Code: "KeyC", Down: true},
		{Type: "key", Code: "KeyC", Down: true},
	} {
		if err := s.apply(in); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.heldKeys) != 3 {
		t.Fatalf("heldKeys count = %d, want 3", len(s.heldKeys))
	}

	b.inputs = nil
	if err := s.releaseAll(); err != nil {
		t.Fatal(err)
	}
	if len(b.inputs) != 1 || len(b.inputs[0]) != 3 {
		t.Fatalf("release batch = %+v", b.inputs)
	}
	// First released key must be non-modifier KeyC (vk 0x43), followed by modifiers ControlRight (extended) and ShiftLeft.
	k0 := b.inputs[0][0].asKeybd()
	k1 := b.inputs[0][1].asKeybd()
	k2 := b.inputs[0][2].asKeybd()
	if k0.wVk != 0x43 || k0.dwFlags != keyEventKeyUp {
		t.Fatalf("first released key = %+v, want KeyC up", k0)
	}
	if k1.wVk != 0xA3 || k1.dwFlags != (keyEventKeyUp|keyEventExtendedKey) {
		t.Fatalf("second released key = %+v, want ControlRight extended up", k1)
	}
	if k2.wVk != 0xA0 || k2.dwFlags != keyEventKeyUp {
		t.Fatalf("third released key = %+v, want ShiftLeft up", k2)
	}

	// Second release is idempotent and sends nothing.
	b.inputs = nil
	if err := s.releaseAll(); err != nil {
		t.Fatal(err)
	}
	if len(b.inputs) != 0 {
		t.Fatalf("second release sent unexpected inputs: %+v", b.inputs)
	}

	// Verify SendInput failure during Apply releases already held keys.
	if err := s.apply(Input{Type: "key", Code: "AltLeft", Down: true}); err != nil {
		t.Fatal(err)
	}
	b.failSendAtCall = b.sendCallCount + 1
	if err := s.apply(Input{Type: "key", Code: "Tab", Down: true}); err == nil {
		t.Fatal("expected SendInput error")
	}
	if len(s.heldKeys) != 0 {
		t.Fatalf("heldKeys not released after SendInput failure: %+v", s.heldKeys)
	}
}

func TestTextUnicodeAndSurrogatePairs(t *testing.T) {
	b := newFakeDesktopBackend(1920, 1080)
	s := newDesktopState(b)

	text := "中😀"
	wantUnits := utf16.Encode([]rune(text))
	if len(wantUnits) != 3 {
		t.Fatalf("expected 3 UTF-16 code units (1 BMP + 2 surrogate pair), got %d", len(wantUnits))
	}
	if err := s.apply(Input{Type: "text", Text: text}); err != nil {
		t.Fatal(err)
	}
	if len(b.inputs) != 1 || len(b.inputs[0]) != 6 {
		t.Fatalf("expected 6 KEYBDINPUT events, got %+v", b.inputs)
	}
	for i, u := range wantUnits {
		down := b.inputs[0][i*2].asKeybd()
		up := b.inputs[0][i*2+1].asKeybd()
		if down.wVk != 0 || down.wScan != u || down.dwFlags != keyEventUnicode {
			t.Fatalf("unit %d down = %+v, want scan %#x", i, down, u)
		}
		if up.wVk != 0 || up.wScan != u || up.dwFlags != (keyEventUnicode|keyEventKeyUp) {
			t.Fatalf("unit %d up = %+v, want scan %#x", i, up, u)
		}
	}
}

func TestClipboardReadWriteAndLimits(t *testing.T) {
	b := newFakeDesktopBackend(1920, 1080)
	s := newDesktopState(b)

	cases := []string{
		"",
		"一般純文字",
		"第一行\n第二行\r\n第三行",
		"Emoji 測試 🎉🚀",
		strings.Repeat("甲", maxClipboardBytes/3),
	}
	for _, tc := range cases {
		if err := s.writeClipboard(tc); err != nil {
			t.Fatalf("writeClipboard(%d bytes) failed: %v", len(tc), err)
		}
		got, err := s.readClipboard()
		if err != nil {
			t.Fatalf("readClipboard failed: %v", err)
		}
		if got != tc {
			t.Fatalf("round-trip mismatch: got len %d, want len %d", len(got), len(tc))
		}
	}

	// Format unavailable returns empty string without error.
	b.formatAvailable = false
	if got, err := s.readClipboard(); err != nil || got != "" {
		t.Fatalf("unavailable format: got %q, err %v", got, err)
	}
	b.formatAvailable = true

	// Establish baseline clipboard content "preserved-content" to verify allocation-before-empty order.
	if err := s.writeClipboard("preserved-content"); err != nil {
		t.Fatal(err)
	}
	openedBefore := len(b.openedHWNDs)
	emptyBefore := b.emptyCalled
	b.freedHandles = nil

	// 1. GlobalAlloc failure must NOT call openClipboard or emptyClipboard, and must preserve existing clipboard.
	b.allocErr = errors.New("GlobalAlloc out of memory")
	if err := s.writeClipboard("should-not-wipe"); err == nil {
		t.Fatal("expected GlobalAlloc error")
	}
	b.allocErr = nil
	if len(b.openedHWNDs) != openedBefore || b.emptyCalled != emptyBefore {
		t.Fatalf("GlobalAlloc failure touched clipboard: opened=%d->%d empty=%d->%d",
			openedBefore, len(b.openedHWNDs), emptyBefore, b.emptyCalled)
	}
	if got, err := s.readClipboard(); err != nil || got != "preserved-content" {
		t.Fatalf("clipboard after GlobalAlloc failure = %q, err = %v", got, err)
	}

	// 2. GlobalLock failure must free allocated hMem, must NOT call openClipboard or emptyClipboard, and must preserve existing clipboard.
	openedBefore = len(b.openedHWNDs)
	emptyBefore = b.emptyCalled
	b.freedHandles = nil
	b.lockErr = errors.New("GlobalLock failed")
	if err := s.writeClipboard("should-not-wipe"); err == nil {
		t.Fatal("expected GlobalLock error")
	}
	b.lockErr = nil
	if len(b.freedHandles) != 1 {
		t.Fatalf("expected GlobalFree on GlobalLock failure, freed=%v", b.freedHandles)
	}
	if len(b.openedHWNDs) != openedBefore || b.emptyCalled != emptyBefore {
		t.Fatalf("GlobalLock failure touched clipboard: opened=%d->%d empty=%d->%d",
			openedBefore, len(b.openedHWNDs), emptyBefore, b.emptyCalled)
	}
	if got, err := s.readClipboard(); err != nil || got != "preserved-content" {
		t.Fatalf("clipboard after GlobalLock failure = %q, err = %v", got, err)
	}

	// 3. OpenClipboard failure must free allocated hMem, must NOT call emptyClipboard, and must preserve existing clipboard.
	emptyBefore = b.emptyCalled
	b.freedHandles = nil
	b.openErr = errors.New("OpenClipboard busy")
	if err := s.writeClipboard("should-not-wipe"); err == nil {
		t.Fatal("expected OpenClipboard error")
	}
	b.openErr = nil
	if len(b.freedHandles) != 1 || b.emptyCalled != emptyBefore {
		t.Fatalf("OpenClipboard failure: freed=%v empty=%d->%d", b.freedHandles, emptyBefore, b.emptyCalled)
	}
	if got, err := s.readClipboard(); err != nil || got != "preserved-content" {
		t.Fatalf("clipboard after OpenClipboard failure = %q, err = %v", got, err)
	}

	// 4. EmptyClipboard failure must free allocated hMem, close clipboard, and preserve existing clipboard.
	closeBefore := b.closeCalled
	b.freedHandles = nil
	b.emptyErr = errors.New("EmptyClipboard failed")
	if err := s.writeClipboard("should-not-wipe"); err == nil {
		t.Fatal("expected EmptyClipboard error")
	}
	b.emptyErr = nil
	if len(b.freedHandles) != 1 || b.closeCalled != closeBefore+1 {
		t.Fatalf("EmptyClipboard failure: freed=%v close=%d->%d", b.freedHandles, closeBefore, b.closeCalled)
	}
	if got, err := s.readClipboard(); err != nil || got != "preserved-content" {
		t.Fatalf("clipboard after EmptyClipboard failure = %q, err = %v", got, err)
	}

	// 5. SetClipboardData failure frees untransferred global memory handle and closes clipboard.
	closeBefore = b.closeCalled
	b.setDataErr = errors.New("SetClipboardData denied")
	b.freedHandles = nil
	if err := s.writeClipboard("test"); err == nil {
		t.Fatal("expected SetClipboardData error")
	}
	if len(b.freedHandles) != 1 || b.closeCalled != closeBefore+1 {
		t.Fatalf("expected GlobalFree and CloseClipboard on failed SetClipboardData, freed=%v close=%d->%d",
			b.freedHandles, closeBefore, b.closeCalled)
	}
	b.setDataErr = nil

	// Oversized remote clipboard (> 64 KiB) is rejected on read.
	oversized := utf16.Encode([]rune(strings.Repeat("a", maxClipboardBytes+10)))
	oversized = append(oversized, 0)
	b.clipData = oversized
	b.currentClipHMem = 0
	if _, err := s.readClipboard(); err == nil {
		t.Fatal("expected oversized clipboard read to fail")
	}

	// Verify every openClipboard call received the non-null owner HWND.
	if len(b.openedHWNDs) == 0 {
		t.Fatal("expected openClipboard calls")
	}
	for i, h := range b.openedHWNDs {
		if h != b.clipboardHWND || h == 0 {
			t.Fatalf("openClipboard call %d used hwnd %#x, want %#x", i, h, b.clipboardHWND)
		}
	}

	// Null owner HWND must be rejected before calling OpenClipboard(0) / EmptyClipboard.
	sNull := newDesktopStateWithHWND(b, 0)
	if err := sNull.writeClipboard("test"); err == nil {
		t.Fatal("expected writeClipboard with null owner HWND to fail")
	}
	if _, err := sNull.readClipboard(); err == nil {
		t.Fatal("expected readClipboard with null owner HWND to fail")
	}
}

func TestBgraToRGBA(t *testing.T) {
	// 1:1 fast path (2x2)
	src := []byte{
		10, 20, 30, 0,
		40, 50, 60, 128,
		70, 80, 90, 255,
		100, 110, 120, 42,
	}
	dst := image.NewRGBA(image.Rect(0, 0, 2, 2))
	bgraToRGBA(dst, src, 2, 2)
	want := []byte{
		30, 20, 10, 255,
		60, 50, 40, 255,
		90, 80, 70, 255,
		120, 110, 100, 255,
	}
	for i := range want {
		if dst.Pix[i] != want[i] {
			t.Fatalf("1:1 byte %d = %d, want %d", i, dst.Pix[i], want[i])
		}
	}

	// Scaled path (4x2 -> 2x1)
	srcScaled := make([]byte, 4*2*4)
	srcScaled[0], srcScaled[1], srcScaled[2] = 11, 22, 33
	srcScaled[8], srcScaled[9], srcScaled[10] = 44, 55, 66
	dstScaled := image.NewRGBA(image.Rect(0, 0, 2, 1))
	bgraToRGBA(dstScaled, srcScaled, 4, 2)
	if dstScaled.Pix[0] != 33 || dstScaled.Pix[1] != 22 || dstScaled.Pix[2] != 11 || dstScaled.Pix[3] != 255 {
		t.Fatalf("scaled pixel 0 = %v", dstScaled.Pix[0:4])
	}
	if dstScaled.Pix[4] != 66 || dstScaled.Pix[5] != 55 || dstScaled.Pix[6] != 44 || dstScaled.Pix[7] != 255 {
		t.Fatalf("scaled pixel 1 = %v", dstScaled.Pix[4:8])
	}
}

func TestXButtonsInjectXFlagsAndReleaseAll(t *testing.T) {
	for _, tc := range []struct {
		button int
		data   uint32
	}{{3, 1}, {4, 2}} {
		b := newFakeDesktopBackend(1920, 1080)
		s := newDesktopState(b)
		in := Input{Type: "pointer", Kind: "down", X: 0.5, Y: 0.5, Button: tc.button, Width: 1920, Height: 1080}
		if err := s.apply(in); err != nil {
			t.Fatal(err)
		}
		mi := b.inputs[0][0].mi
		if mi.dwFlags != (mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk|mouseEventXDown) || mi.mouseData != tc.data {
			t.Fatalf("button %d down = %+v", tc.button, mi)
		}
		if !s.heldButtons[tc.button] {
			t.Fatalf("button %d not tracked as held", tc.button)
		}
		b.inputs = nil
		if err := s.releaseAll(); err != nil {
			t.Fatal(err)
		}
		mi = b.inputs[0][0].mi
		if mi.dwFlags != mouseEventXUp || mi.mouseData != tc.data || s.heldButtons[tc.button] {
			t.Fatalf("button %d release = %+v held=%v", tc.button, mi, s.heldButtons)
		}
		in.Kind = "up"
		if err := s.apply(in); err != nil {
			t.Fatal(err)
		}
		mi = b.inputs[len(b.inputs)-1][0].mi
		if mi.dwFlags != (mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk|mouseEventXUp) || mi.mouseData != tc.data {
			t.Fatalf("button %d up = %+v", tc.button, mi)
		}
	}
}

func TestPointerOnSecondaryMonitorUsesVirtualDeskCoordinates(t *testing.T) {
	b := newFakeDesktopBackend(1920, 1080)
	b.monitors = []Display{
		{Name: "primary", X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true},
		{Name: "left", X: -1280, Y: 0, Width: 1280, Height: 1024},
	}
	s := newDesktopState(b)
	// Display 1 is the left monitor (sorted by X after the primary); its right edge meets the primary's left edge.
	in := Input{Type: "pointer", Kind: "move", X: 1, Y: 0, Width: 1280, Height: 1024, Display: 1}
	if err := s.apply(in); err != nil {
		t.Fatal(err)
	}
	mi := b.inputs[0][0].mi
	// Virtual screen spans x -1280..1919 (3200 px); the left monitor starts at the virtual origin, so its pixel 1279 is 1279 from it.
	if want := int32(math.Round(float64(1279) * 65535 / 3199)); abs32(mi.dx-want) > 1 || mi.dy != 0 || mi.dwFlags&mouseEventVirtualDesk == 0 {
		t.Fatalf("mouseInput = %+v, want dx near %d with VIRTUALDESK", mi, want)
	}
	// The size check compares against the selected monitor, not the primary.
	in.Width, in.Height = 1920, 1080
	if err := s.apply(in); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("err = %v, want size mismatch", err)
	}
	in.Display = 7
	if err := s.apply(in); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("err = %v, want unavailable display", err)
	}
}
