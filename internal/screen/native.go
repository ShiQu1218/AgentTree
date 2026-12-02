package screen

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const (
	maxTextBytes         = 8 * 1024
	maxClipboardBytes    = 64 * 1024
	maxScreenDimension   = 32767
	maxWheelInput        = 1e6
	maxWheelDeltaPerStep = 1200.0
	wheelDelta           = 120.0

	inputMouse    = 0
	inputKeyboard = 1

	mouseEventMove        = 0x0001
	mouseEventLeftDown    = 0x0002
	mouseEventLeftUp      = 0x0004
	mouseEventRightDown   = 0x0008
	mouseEventRightUp     = 0x0010
	mouseEventMiddleDown  = 0x0020
	mouseEventMiddleUp    = 0x0040
	mouseEventXDown       = 0x0080
	mouseEventXUp         = 0x0100
	mouseEventWheel       = 0x0800
	mouseEventHWheel      = 0x1000
	mouseEventVirtualDesk = 0x4000
	mouseEventAbsolute    = 0x8000

	keyEventExtendedKey = 0x0001
	keyEventKeyUp       = 0x0002
	keyEventUnicode     = 0x0004

	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

var ErrDesktopClosed = errors.New("desktop session is closed")

// ErrInputBlocked means Windows UIPI refused injected input, typically because an elevated window
// such as Task Manager or a UAC prompt is in the foreground and this process runs unelevated.
var ErrInputBlocked = errors.New("input blocked by an elevated window")

// Frame pairs an encoded JPEG frame with the physical pixel dimensions of its monitor at capture time.
type Frame struct {
	JPEG   []byte
	Width  int
	Height int
}

// Input represents a validated client input event dispatched to the native desktop.
type Input struct {
	Type   string  `json:"type"`
	Kind   string  `json:"kind,omitempty"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	DX     float64 `json:"dx,omitempty"`
	DY     float64 `json:"dy,omitempty"`
	Button int     `json:"button,omitempty"`
	Width  int     `json:"width,omitempty"`
	Height int     `json:"height,omitempty"`
	Code   string  `json:"code,omitempty"`
	Down   bool    `json:"down,omitempty"`
	Text   string  `json:"text,omitempty"`
	// Display selects the monitor that pointer and wheel coordinates are relative to; 0 is the primary monitor.
	Display int `json:"display,omitempty"`
}

type keySpec struct {
	vk       uint16
	scan     uint16
	extended bool
	modifier bool
}

// keyWhitelist maps allowed browser KeyboardEvent.code values to Windows virtual-key and Set 1 scan codes.
var keyWhitelist = map[string]keySpec{
	// Letters
	"KeyA": {vk: 0x41, scan: 0x1E},
	"KeyB": {vk: 0x42, scan: 0x30},
	"KeyC": {vk: 0x43, scan: 0x2E},
	"KeyD": {vk: 0x44, scan: 0x20},
	"KeyE": {vk: 0x45, scan: 0x12},
	"KeyF": {vk: 0x46, scan: 0x21},
	"KeyG": {vk: 0x47, scan: 0x22},
	"KeyH": {vk: 0x48, scan: 0x23},
	"KeyI": {vk: 0x49, scan: 0x17},
	"KeyJ": {vk: 0x4A, scan: 0x24},
	"KeyK": {vk: 0x4B, scan: 0x25},
	"KeyL": {vk: 0x4C, scan: 0x26},
	"KeyM": {vk: 0x4D, scan: 0x32},
	"KeyN": {vk: 0x4E, scan: 0x31},
	"KeyO": {vk: 0x4F, scan: 0x18},
	"KeyP": {vk: 0x50, scan: 0x19},
	"KeyQ": {vk: 0x51, scan: 0x10},
	"KeyR": {vk: 0x52, scan: 0x13},
	"KeyS": {vk: 0x53, scan: 0x1F},
	"KeyT": {vk: 0x54, scan: 0x14},
	"KeyU": {vk: 0x55, scan: 0x16},
	"KeyV": {vk: 0x56, scan: 0x2F},
	"KeyW": {vk: 0x57, scan: 0x11},
	"KeyX": {vk: 0x58, scan: 0x2D},
	"KeyY": {vk: 0x59, scan: 0x15},
	"KeyZ": {vk: 0x5A, scan: 0x2C},

	// Top-row digits
	"Digit1": {vk: 0x31, scan: 0x02},
	"Digit2": {vk: 0x32, scan: 0x03},
	"Digit3": {vk: 0x33, scan: 0x04},
	"Digit4": {vk: 0x34, scan: 0x05},
	"Digit5": {vk: 0x35, scan: 0x06},
	"Digit6": {vk: 0x36, scan: 0x07},
	"Digit7": {vk: 0x37, scan: 0x08},
	"Digit8": {vk: 0x38, scan: 0x09},
	"Digit9": {vk: 0x39, scan: 0x0A},
	"Digit0": {vk: 0x30, scan: 0x0B},

	// Modifiers (left and right explicitly distinguished)
	"ShiftLeft":    {vk: 0xA0, scan: 0x2A, modifier: true},
	"ShiftRight":   {vk: 0xA1, scan: 0x36, modifier: true},
	"ControlLeft":  {vk: 0xA2, scan: 0x1D, modifier: true},
	"ControlRight": {vk: 0xA3, scan: 0x1D, extended: true, modifier: true},
	"AltLeft":      {vk: 0xA4, scan: 0x38, modifier: true},
	"AltRight":     {vk: 0xA5, scan: 0x38, extended: true, modifier: true},
	"MetaLeft":     {vk: 0x5B, scan: 0x5B, extended: true, modifier: true},
	"MetaRight":    {vk: 0x5C, scan: 0x5C, extended: true, modifier: true},

	// Navigation, editing, and system keys
	"Enter":       {vk: 0x0D, scan: 0x1C},
	"Escape":      {vk: 0x1B, scan: 0x01},
	"Backspace":   {vk: 0x08, scan: 0x0E},
	"Tab":         {vk: 0x09, scan: 0x0F},
	"Space":       {vk: 0x20, scan: 0x39},
	"CapsLock":    {vk: 0x14, scan: 0x3A},
	"ScrollLock":  {vk: 0x91, scan: 0x46},
	"NumLock":     {vk: 0x90, scan: 0x45, extended: true},
	"ContextMenu": {vk: 0x5D, scan: 0x5D, extended: true},
	"PrintScreen": {vk: 0x2C, scan: 0x37, extended: true},
	"Pause":       {vk: 0x13, scan: 0x45},
	"Insert":      {vk: 0x2D, scan: 0x52, extended: true},
	"Delete":      {vk: 0x2E, scan: 0x53, extended: true},
	"Home":        {vk: 0x24, scan: 0x47, extended: true},
	"End":         {vk: 0x23, scan: 0x4F, extended: true},
	"PageUp":      {vk: 0x21, scan: 0x49, extended: true},
	"PageDown":    {vk: 0x22, scan: 0x51, extended: true},
	"ArrowUp":     {vk: 0x26, scan: 0x48, extended: true},
	"ArrowDown":   {vk: 0x28, scan: 0x50, extended: true},
	"ArrowLeft":   {vk: 0x25, scan: 0x4B, extended: true},
	"ArrowRight":  {vk: 0x27, scan: 0x4D, extended: true},

	// Punctuation and OEM keys
	"Minus":         {vk: 0xBD, scan: 0x0C},
	"Equal":         {vk: 0xBB, scan: 0x0D},
	"BracketLeft":   {vk: 0xDB, scan: 0x1A},
	"BracketRight":  {vk: 0xDD, scan: 0x1B},
	"Backslash":     {vk: 0xDC, scan: 0x2B},
	"IntlBackslash": {vk: 0xE2, scan: 0x56},
	"Semicolon":     {vk: 0xBA, scan: 0x27},
	"Quote":         {vk: 0xDE, scan: 0x28},
	"Backquote":     {vk: 0xC0, scan: 0x29},
	"Comma":         {vk: 0xBC, scan: 0x33},
	"Period":        {vk: 0xBE, scan: 0x34},
	"Slash":         {vk: 0xBF, scan: 0x35},

	// Function keys
	"F1":  {vk: 0x70, scan: 0x3B},
	"F2":  {vk: 0x71, scan: 0x3C},
	"F3":  {vk: 0x72, scan: 0x3D},
	"F4":  {vk: 0x73, scan: 0x3E},
	"F5":  {vk: 0x74, scan: 0x3F},
	"F6":  {vk: 0x75, scan: 0x40},
	"F7":  {vk: 0x76, scan: 0x41},
	"F8":  {vk: 0x77, scan: 0x42},
	"F9":  {vk: 0x78, scan: 0x43},
	"F10": {vk: 0x79, scan: 0x44},
	"F11": {vk: 0x7A, scan: 0x57},
	"F12": {vk: 0x7B, scan: 0x58},
	"F13": {vk: 0x7C, scan: 0x64},
	"F14": {vk: 0x7D, scan: 0x65},
	"F15": {vk: 0x7E, scan: 0x66},
	"F16": {vk: 0x7F, scan: 0x67},
	"F17": {vk: 0x80, scan: 0x68},
	"F18": {vk: 0x81, scan: 0x69},
	"F19": {vk: 0x82, scan: 0x6A},
	"F20": {vk: 0x83, scan: 0x6B},
	"F21": {vk: 0x84, scan: 0x6C},
	"F22": {vk: 0x85, scan: 0x6D},
	"F23": {vk: 0x86, scan: 0x6E},
	"F24": {vk: 0x87, scan: 0x76},

	// Numpad
	"Numpad0":        {vk: 0x60, scan: 0x52},
	"Numpad1":        {vk: 0x61, scan: 0x4F},
	"Numpad2":        {vk: 0x62, scan: 0x50},
	"Numpad3":        {vk: 0x63, scan: 0x51},
	"Numpad4":        {vk: 0x64, scan: 0x4B},
	"Numpad5":        {vk: 0x65, scan: 0x4C},
	"Numpad6":        {vk: 0x66, scan: 0x4D},
	"Numpad7":        {vk: 0x67, scan: 0x47},
	"Numpad8":        {vk: 0x68, scan: 0x48},
	"Numpad9":        {vk: 0x69, scan: 0x49},
	"NumpadMultiply": {vk: 0x6A, scan: 0x37},
	"NumpadAdd":      {vk: 0x6B, scan: 0x4E},
	"NumpadSubtract": {vk: 0x6D, scan: 0x4A},
	"NumpadDecimal":  {vk: 0x6E, scan: 0x53},
	"NumpadDivide":   {vk: 0x6F, scan: 0x35, extended: true},
	"NumpadEnter":    {vk: 0x0D, scan: 0x1C, extended: true},
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func validNormalizedCoord(v float64) bool {
	return isFinite(v) && v >= 0 && v <= 1
}

func validDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= maxScreenDimension && h <= maxScreenDimension
}

// ValidateInput checks that an Input conforms to the fixed remote desktop wire contract.
func ValidateInput(in Input) error {
	switch in.Type {
	case "pointer":
		if in.DX != 0 || in.DY != 0 || in.Code != "" || in.Down || in.Text != "" {
			return errors.New("pointer input has unexpected fields")
		}
		if !validNormalizedCoord(in.X) || !validNormalizedCoord(in.Y) {
			return errors.New("pointer coordinates must be finite values in [0, 1]")
		}
		if !validDimensions(in.Width, in.Height) {
			return errors.New("pointer dimensions are invalid")
		}
		switch in.Kind {
		case "move":
			if in.Button != 0 {
				return errors.New("pointer move must not specify a button")
			}
		case "down", "up":
			if in.Button < 0 || in.Button > 4 {
				return errors.New("pointer button must be 0 to 4")
			}
		default:
			return fmt.Errorf("invalid pointer kind %q", in.Kind)
		}
		return nil

	case "wheel":
		if in.Kind != "" || in.Button != 0 || in.Code != "" || in.Down || in.Text != "" {
			return errors.New("wheel input has unexpected fields")
		}
		if !validNormalizedCoord(in.X) || !validNormalizedCoord(in.Y) {
			return errors.New("wheel coordinates must be finite values in [0, 1]")
		}
		if !isFinite(in.DX) || !isFinite(in.DY) || math.Abs(in.DX) > maxWheelInput || math.Abs(in.DY) > maxWheelInput {
			return errors.New("wheel delta must be finite and within range")
		}
		if !validDimensions(in.Width, in.Height) {
			return errors.New("wheel dimensions are invalid")
		}
		return nil

	case "key":
		if in.Kind != "" || in.X != 0 || in.Y != 0 || in.DX != 0 || in.DY != 0 || in.Button != 0 || in.Width != 0 || in.Height != 0 || in.Text != "" {
			return errors.New("key input has unexpected fields")
		}
		if _, ok := keyWhitelist[in.Code]; !ok {
			return fmt.Errorf("unsupported key code %q", in.Code)
		}
		return nil

	case "text":
		if in.Kind != "" || in.X != 0 || in.Y != 0 || in.DX != 0 || in.DY != 0 || in.Button != 0 || in.Width != 0 || in.Height != 0 || in.Code != "" || in.Down {
			return errors.New("text input has unexpected fields")
		}
		if len(in.Text) == 0 {
			return errors.New("text input must not be empty")
		}
		if len(in.Text) > maxTextBytes {
			return fmt.Errorf("text input exceeds %d bytes", maxTextBytes)
		}
		if !utf8.ValidString(in.Text) {
			return errors.New("text input is not valid UTF-8")
		}
		if strings.IndexByte(in.Text, 0) >= 0 {
			return errors.New("text input must not contain NUL")
		}
		return nil

	default:
		return fmt.Errorf("unsupported input type %q", in.Type)
	}
}

func validateClipboardText(text string) error {
	if len(text) > maxClipboardBytes {
		return fmt.Errorf("clipboard text exceeds %d bytes", maxClipboardBytes)
	}
	if !utf8.ValidString(text) {
		return errors.New("clipboard text is not valid UTF-8")
	}
	if strings.IndexByte(text, 0) >= 0 {
		return errors.New("clipboard text must not contain NUL")
	}
	return nil
}

// mouseInput matches Win32 MOUSEINPUT layout.
type mouseInput struct {
	dx          int32
	dy          int32
	mouseData   uint32
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

// keybdInput matches Win32 KEYBDINPUT layout.
type keybdInput struct {
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

// winInput matches Win32 INPUT layout (40 bytes on 64-bit, 28 bytes on 32-bit).
type winInput struct {
	inputType uint32
	mi        mouseInput
}

func newMouseWinInput(dx, dy int32, mouseData, flags uint32) winInput {
	return winInput{
		inputType: inputMouse,
		mi: mouseInput{
			dx:        dx,
			dy:        dy,
			mouseData: mouseData,
			dwFlags:   flags,
		},
	}
}

func newKeyWinInput(vk, scan uint16, flags uint32) winInput {
	var in winInput
	in.inputType = inputKeyboard
	*(*keybdInput)(unsafe.Pointer(&in.mi)) = keybdInput{
		wVk:     vk,
		wScan:   scan,
		dwFlags: flags,
	}
	return in
}

func (in winInput) asKeybd() keybdInput {
	return *(*keybdInput)(unsafe.Pointer(&in.mi))
}

func clampWheelDelta(v float64) float64 {
	if v > maxWheelDeltaPerStep {
		return maxWheelDeltaPerStep
	}
	if v < -maxWheelDeltaPerStep {
		return -maxWheelDeltaPerStep
	}
	return v
}

func buttonDownFlag(button int) uint32 {
	switch button {
	case 0:
		return mouseEventLeftDown
	case 1:
		return mouseEventMiddleDown
	case 2:
		return mouseEventRightDown
	case 3, 4:
		return mouseEventXDown
	default:
		return 0
	}
}

func buttonUpFlag(button int) uint32 {
	switch button {
	case 0:
		return mouseEventLeftUp
	case 1:
		return mouseEventMiddleUp
	case 2:
		return mouseEventRightUp
	case 3, 4:
		return mouseEventXUp
	default:
		return 0
	}
}

// buttonMouseData returns the mouseData payload: XBUTTON1 (1) or XBUTTON2 (2) for buttons 3 and 4.
func buttonMouseData(button int) uint32 {
	if button == 3 || button == 4 {
		return uint32(button - 2)
	}
	return 0
}

// desktopBackend abstracts the OS thread's native Win32 input and clipboard calls.
type desktopBackend interface {
	setThreadDpiAwareness(ctx uintptr) uintptr
	createClipboardWindow() (uintptr, error)
	destroyClipboardWindow(hwnd uintptr)
	pumpMessages(hwnd uintptr)
	displays() []Display
	sendInputs(inputs []winInput) error
	openClipboard(hwnd uintptr) error
	closeClipboard() error
	emptyClipboard() error
	isFormatAvailable(format uint32) bool
	getClipboardData(format uint32) (uintptr, error)
	setClipboardData(format uint32, hMem uintptr) error
	globalAlloc(flags uint32, size uintptr) (uintptr, error)
	globalFree(hMem uintptr)
	globalLock(hMem uintptr) (unsafe.Pointer, error)
	globalUnlock(hMem uintptr)
	globalSize(hMem uintptr) uintptr
}

// desktopState holds the per-controller state on the Desktop's locked OS thread.
type desktopState struct {
	backend       desktopBackend
	clipboardHWND uintptr
	lastDisplay   int
	lastWidth     int
	lastHeight    int
	wheelAccumX   float64
	wheelAccumY   float64
	heldButtons   [5]bool
	heldKeys      map[string]keySpec
}

func newDesktopState(b desktopBackend) *desktopState {
	var hwnd uintptr
	if b != nil {
		hwnd, _ = b.createClipboardWindow()
	}
	return newDesktopStateWithHWND(b, hwnd)
}

func newDesktopStateWithHWND(b desktopBackend, hwnd uintptr) *desktopState {
	return &desktopState{
		backend:       b,
		clipboardHWND: hwnd,
		heldKeys:      make(map[string]keySpec),
	}
}

// resolveDisplay returns the selected monitor and all monitors after checking the client's frame size against it.
func (s *desktopState) resolveDisplay(display, wantW, wantH int) (Display, []Display, error) {
	all := orderDisplays(s.backend.displays())
	cur, ok := displayByIndex(all, display)
	if !ok || cur.Width <= 0 || cur.Height <= 0 {
		_ = s.releaseAll()
		return Display{}, nil, fmt.Errorf("display %d is not available", display)
	}
	if s.lastWidth != 0 && s.lastHeight != 0 && s.lastDisplay == display && (s.lastWidth != cur.Width || s.lastHeight != cur.Height) {
		_ = s.releaseAll()
	}
	s.lastDisplay, s.lastWidth, s.lastHeight = display, cur.Width, cur.Height
	if wantW != cur.Width || wantH != cur.Height {
		_ = s.releaseAll()
		return Display{}, nil, fmt.Errorf("desktop size mismatch: input %dx%d != current %dx%d", wantW, wantH, cur.Width, cur.Height)
	}
	return cur, all, nil
}

func (s *desktopState) apply(in Input) error {
	if err := ValidateInput(in); err != nil {
		return err
	}

	switch in.Type {
	case "pointer":
		cur, all, err := s.resolveDisplay(in.Display, in.Width, in.Height)
		if err != nil {
			return err
		}
		absX, absY := virtualDeskAbsolute(in.X, in.Y, cur, all)
		flags := uint32(mouseEventMove | mouseEventAbsolute | mouseEventVirtualDesk)
		switch in.Kind {
		case "down":
			flags |= buttonDownFlag(in.Button)
		case "up":
			flags |= buttonUpFlag(in.Button)
		}
		if err := s.backend.sendInputs([]winInput{newMouseWinInput(absX, absY, buttonMouseData(in.Button), flags)}); err != nil {
			_ = s.releaseAll()
			return err
		}
		switch in.Kind {
		case "down":
			s.heldButtons[in.Button] = true
		case "up":
			s.heldButtons[in.Button] = false
		}
		return nil

	case "wheel":
		cur, all, err := s.resolveDisplay(in.Display, in.Width, in.Height)
		if err != nil {
			return err
		}
		absX, absY := virtualDeskAbsolute(in.X, in.Y, cur, all)

		s.wheelAccumX += clampWheelDelta(in.DX)
		s.wheelAccumY += clampWheelDelta(in.DY)

		stepsX := int32(s.wheelAccumX / wheelDelta)
		stepsY := int32(s.wheelAccumY / wheelDelta)

		inputs := make([]winInput, 0, 3)
		inputs = append(inputs, newMouseWinInput(absX, absY, 0, mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk))
		if stepsY != 0 {
			s.wheelAccumY -= float64(stepsY) * wheelDelta
			// Browser positive DY scrolls down; Win32 MOUSEEVENTF_WHEEL negative delta scrolls down.
			wheelAmount := -stepsY * int32(wheelDelta)
			inputs = append(inputs, newMouseWinInput(absX, absY, uint32(wheelAmount), mouseEventWheel|mouseEventAbsolute|mouseEventVirtualDesk))
		}
		if stepsX != 0 {
			s.wheelAccumX -= float64(stepsX) * wheelDelta
			// Browser positive DX scrolls right; Win32 MOUSEEVENTF_HWHEEL positive delta scrolls right.
			wheelAmount := stepsX * int32(wheelDelta)
			inputs = append(inputs, newMouseWinInput(absX, absY, uint32(wheelAmount), mouseEventHWheel|mouseEventAbsolute|mouseEventVirtualDesk))
		}
		if err := s.backend.sendInputs(inputs); err != nil {
			_ = s.releaseAll()
			return err
		}
		return nil

	case "key":
		spec := keyWhitelist[in.Code]
		var flags uint32
		if spec.extended {
			flags |= keyEventExtendedKey
		}
		if !in.Down {
			flags |= keyEventKeyUp
		}
		if err := s.backend.sendInputs([]winInput{newKeyWinInput(spec.vk, spec.scan, flags)}); err != nil {
			_ = s.releaseAll()
			return err
		}
		if in.Down {
			s.heldKeys[in.Code] = spec
		} else {
			delete(s.heldKeys, in.Code)
		}
		return nil

	case "text":
		units := utf16.Encode([]rune(in.Text))
		inputs := make([]winInput, 0, len(units)*2)
		for _, u := range units {
			inputs = append(inputs,
				newKeyWinInput(0, u, keyEventUnicode),
				newKeyWinInput(0, u, keyEventUnicode|keyEventKeyUp),
			)
		}
		if err := s.backend.sendInputs(inputs); err != nil {
			_ = s.releaseAll()
			return err
		}
		return nil

	default:
		return fmt.Errorf("unsupported input type %q", in.Type)
	}
}

func (s *desktopState) releaseAll() error {
	s.wheelAccumX = 0
	s.wheelAccumY = 0

	var inputs []winInput
	for btn := range s.heldButtons {
		if s.heldButtons[btn] {
			inputs = append(inputs, newMouseWinInput(0, 0, buttonMouseData(btn), buttonUpFlag(btn)))
			s.heldButtons[btn] = false
		}
	}

	if len(s.heldKeys) > 0 {
		codes := make([]string, 0, len(s.heldKeys))
		for code := range s.heldKeys {
			codes = append(codes, code)
		}
		// Release non-modifier keys before modifier keys in deterministic order.
		sort.Slice(codes, func(i, j int) bool {
			mi := s.heldKeys[codes[i]].modifier
			mj := s.heldKeys[codes[j]].modifier
			if mi != mj {
				return !mi
			}
			return codes[i] < codes[j]
		})
		for _, code := range codes {
			spec := s.heldKeys[code]
			flags := uint32(keyEventKeyUp)
			if spec.extended {
				flags |= keyEventExtendedKey
			}
			inputs = append(inputs, newKeyWinInput(spec.vk, spec.scan, flags))
			delete(s.heldKeys, code)
		}
	}

	if len(inputs) == 0 {
		return nil
	}
	if err := s.backend.sendInputs(inputs); err != nil {
		// Best-effort per-input fallback if batch release failed.
		for _, single := range inputs {
			_ = s.backend.sendInputs([]winInput{single})
		}
		return fmt.Errorf("release held inputs: %w", err)
	}
	return nil
}

func (s *desktopState) readClipboard() (string, error) {
	if s.clipboardHWND == 0 {
		return "", errors.New("clipboard owner window is not initialized")
	}
	if err := s.backend.openClipboard(s.clipboardHWND); err != nil {
		return "", err
	}
	defer func() { _ = s.backend.closeClipboard() }()

	if !s.backend.isFormatAvailable(cfUnicodeText) {
		return "", nil
	}
	hMem, err := s.backend.getClipboardData(cfUnicodeText)
	if err != nil || hMem == 0 {
		if err != nil {
			return "", err
		}
		return "", errors.New("GetClipboardData returned null handle")
	}
	size := s.backend.globalSize(hMem)
	if size < 2 {
		return "", errors.New("GlobalSize returned invalid size")
	}
	ptr, err := s.backend.globalLock(hMem)
	if err != nil || ptr == nil {
		if err != nil {
			return "", err
		}
		return "", errors.New("GlobalLock failed")
	}
	defer s.backend.globalUnlock(hMem)

	totalUnits := int(size / 2)
	maxUnitsToInspect := maxClipboardBytes + 1
	inspectUnits := totalUnits
	if inspectUnits > maxUnitsToInspect {
		inspectUnits = maxUnitsToInspect
	}
	u16 := unsafe.Slice((*uint16)(ptr), inspectUnits)
	nulIdx := -1
	for i, v := range u16 {
		if v == 0 {
			nulIdx = i
			break
		}
	}
	if nulIdx < 0 {
		if totalUnits > maxClipboardBytes {
			return "", fmt.Errorf("clipboard text exceeds %d bytes", maxClipboardBytes)
		}
		nulIdx = inspectUnits
	}

	text := string(utf16.Decode(u16[:nulIdx]))
	if err := validateClipboardText(text); err != nil {
		return "", err
	}
	return text, nil
}

func (s *desktopState) writeClipboard(text string) error {
	if err := validateClipboardText(text); err != nil {
		return err
	}
	if s.clipboardHWND == 0 {
		return errors.New("clipboard owner window is not initialized")
	}
	u16 := append(utf16.Encode([]rune(text)), 0)
	byteLen := uintptr(len(u16) * 2)

	// Allocate, lock, and populate the movable global memory block before opening
	// or emptying the OS clipboard so allocation/lock failures never wipe existing clipboard data.
	hMem, err := s.backend.globalAlloc(gmemMoveable, byteLen)
	if err != nil || hMem == 0 {
		if err != nil {
			return err
		}
		return errors.New("GlobalAlloc failed")
	}
	ptr, err := s.backend.globalLock(hMem)
	if err != nil || ptr == nil {
		s.backend.globalFree(hMem)
		if err != nil {
			return err
		}
		return errors.New("GlobalLock failed")
	}
	dst := unsafe.Slice((*uint16)(ptr), len(u16))
	copy(dst, u16)
	s.backend.globalUnlock(hMem)

	if err := s.backend.openClipboard(s.clipboardHWND); err != nil {
		s.backend.globalFree(hMem)
		return err
	}
	defer func() { _ = s.backend.closeClipboard() }()

	if err := s.backend.emptyClipboard(); err != nil {
		s.backend.globalFree(hMem)
		return err
	}
	// Once SetClipboardData succeeds, the system owns hMem; only free hMem if SetClipboardData fails.
	if err := s.backend.setClipboardData(cfUnicodeText, hMem); err != nil {
		s.backend.globalFree(hMem)
		return err
	}
	return nil
}

func scaleDimensions(w, h, maxEdge int) (int, int) {
	if w <= maxEdge && h <= maxEdge {
		return w, h
	}
	if w >= h {
		h2 := h * maxEdge / w
		if h2 < 1 {
			h2 = 1
		}
		return maxEdge, h2
	}
	w2 := w * maxEdge / h
	if w2 < 1 {
		w2 = 1
	}
	return w2, maxEdge
}

// bgraToRGBA converts a top-down 32-bit BGRA DIB buffer (w x h) into an RGBA image (w2 x h2)
// without per-pixel heap allocations.
func bgraToRGBA(dst *image.RGBA, src []byte, w, h int) {
	bounds := dst.Bounds()
	w2, h2 := bounds.Dx(), bounds.Dy()
	pix := dst.Pix
	if w == w2 && h == h2 && dst.Stride == w*4 {
		n := w * h * 4
		for i := 0; i < n; i += 4 {
			b := src[i]
			g := src[i+1]
			r := src[i+2]
			pix[i] = r
			pix[i+1] = g
			pix[i+2] = b
			pix[i+3] = 255
		}
		return
	}
	for y := 0; y < h2; y++ {
		sy := (y * h / h2) * w
		rowOff := y * dst.Stride
		for x := 0; x < w2; x++ {
			s := (sy + x*w/w2) * 4
			d := rowOff + x*4
			b := src[s]
			g := src[s+1]
			r := src[s+2]
			pix[d] = r
			pix[d+1] = g
			pix[d+2] = b
			pix[d+3] = 255
		}
	}
}
