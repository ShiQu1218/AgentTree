package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"time"
)

const (
	// cursorPollInterval is how often the host samples the cursor while a control session is open (~60 Hz).
	cursorPollInterval = time.Second / 60

	maxCursorEdge     = 256
	maxCursorPNGBytes = 128 << 10
	// maxCursorShapeCache bounds the HCURSOR -> id cache; it is cleared (ids keep growing) when exceeded.
	maxCursorShapeCache = 128
)

// CursorShape is one rendered cursor image with its hotspot.
type CursorShape struct {
	PNG           []byte
	HotX, HotY    int
	Width, Height int
}

// CursorSample is one reading of the host cursor. Handle identifies the shape; PX and PY are virtual-desktop physical
// pixels, which each session maps onto the monitor it selected.
type CursorSample struct {
	Handle  uintptr
	PX, PY  int
	Visible bool
}

// cursorOnDisplay is the position a session viewing display sees: normalized 0..1 on that monitor, the same space as
// pointer input. A cursor that is hidden, or on another monitor, is reported as hidden.
func cursorOnDisplay(smp CursorSample, id int, displays []Display, display int) cursorPos {
	d, ok := displayByIndex(displays, display)
	if !ok || !smp.Visible || d.Width <= 0 || d.Height <= 0 ||
		smp.PX < d.X || smp.PX >= d.X+d.Width || smp.PY < d.Y || smp.PY >= d.Y+d.Height {
		return cursorPos{} // position is meaningless while hidden; keep hidden samples equal for dedupe
	}
	return cursorPos{ID: id, X: float64(smp.PX-d.X) / float64(d.Width), Y: float64(smp.PY-d.Y) / float64(d.Height), Visible: true}
}

// cursorBackend isolates the native cursor APIs so polling and dedupe logic can run against fakes.
type cursorBackend interface {
	// begin prepares the polling goroutine (OS thread, DPI awareness) and returns the matching cleanup.
	begin() func()
	sample() (CursorSample, bool)
	shape(handle uintptr) (CursorShape, error)
}

// CursorMessage is the payload of "cursor" and "cursor-shape" control messages.
type CursorMessage struct {
	ID            int
	X, Y          float64
	Visible       bool
	PNG           []byte
	HotX, HotY    int
	Width, Height int
}

// MarshalJSON emits cursor messages with an integer "id"; the other message types keep the string "id" of acks.
func (m ControlServerMessage) MarshalJSON() ([]byte, error) {
	c := m.Cursor
	switch {
	case c != nil && m.Type == "cursor":
		return json.Marshal(struct {
			Type    string  `json:"type"`
			ID      int     `json:"id"`
			X       float64 `json:"x"`
			Y       float64 `json:"y"`
			Visible bool    `json:"visible"`
		}{m.Type, c.ID, c.X, c.Y, c.Visible})
	case c != nil && m.Type == "cursor-shape":
		return json.Marshal(struct {
			Type   string `json:"type"`
			ID     int    `json:"id"`
			PNG    []byte `json:"png"`
			HotX   int    `json:"hotX"`
			HotY   int    `json:"hotY"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}{m.Type, c.ID, c.PNG, c.HotX, c.HotY, c.Width, c.Height})
	}
	type plain ControlServerMessage // no methods, so no recursion
	return json.Marshal(plain(m))
}

// cursorPoller is the state of one polling run; it lives exactly as long as some session wants cursor data.
type cursorPoller struct {
	cancel context.CancelFunc
	nextID int
	ids    map[uintptr]int // handle -> shape id; 0 marks a shape that failed to convert
	shapes map[int]CursorMessage
}

// cursorPos is the dedupe key for "cursor" messages.
type cursorPos struct {
	ID      int
	X, Y    float64
	Visible bool
}

// sessionCursor is what one session has already been told.
type sessionCursor struct {
	shapes map[int]struct{}
	last   cursorPos
	sent   bool
}

// setCursorBackend overrides the cursor backend and ticker (tests use fakes).
func (m *Manager) setCursorBackend(b cursorBackend, ticker func(time.Duration) (<-chan time.Time, func())) {
	m.mu.Lock()
	m.cursorSource = b
	m.cursorTicker = ticker
	m.mu.Unlock()
}

func realTicker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

func (m *Manager) wantsCursorLocked() bool {
	for s := range m.sessions {
		if s.wantsCursor {
			return true
		}
	}
	return false
}

// syncCursorPollerLocked starts or stops polling to match whether any session wants cursor data.
func (m *Manager) syncCursorPollerLocked() {
	want := m.cursorSource != nil && m.wantsCursorLocked() && m.ctx.Err() == nil
	if !want {
		if m.cursor != nil {
			m.cursor.cancel()
			m.cursor = nil
		}
		return
	}
	if m.cursor != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	p := &cursorPoller{cancel: cancel, nextID: 1, ids: map[uintptr]int{}, shapes: map[int]CursorMessage{}}
	m.cursor = p
	tick := m.cursorTicker
	if tick == nil {
		tick = realTicker
	}
	go m.runCursor(ctx, p, m.cursorSource, tick)
}

func (m *Manager) runCursor(ctx context.Context, p *cursorPoller, b cursorBackend, newTicker func(time.Duration) (<-chan time.Time, func())) {
	defer b.begin()()
	ticks, stop := newTicker(cursorPollInterval)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			m.pollCursor(p, b)
		}
	}
}

// pollCursor reads the cursor once and sends each interested session whatever it has not seen yet.
func (m *Manager) pollCursor(p *cursorPoller, b cursorBackend) {
	smp, ok := b.sample()
	if !ok {
		return
	}
	id := 0
	if smp.Visible && smp.Handle != 0 {
		id = p.shapeID(b, smp.Handle)
	}
	// Enumerate monitors outside m.mu: this runs 60 times a second and every
	// control, frame and session call waits on that lock.
	m.mu.Lock()
	list := m.listDisplays
	m.mu.Unlock()
	var displays []Display
	if list != nil {
		displays = list()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cursor != p {
		return // a newer polling run replaced this one
	}
	if size := m.sizes[0]; len(displays) == 0 && size.width > 0 && size.height > 0 {
		displays = []Display{{Width: size.width, Height: size.height, Primary: true}}
	}
	shape, hasShape := p.shapes[id]
	for s := range m.sessions {
		if s.wantsCursor {
			s.pushCursor(cursorOnDisplay(smp, id, displays, s.display), shape, hasShape)
		}
	}
}

// shapeID returns the id for handle, converting and caching its shape on first sight.
func (p *cursorPoller) shapeID(b cursorBackend, handle uintptr) int {
	if id, ok := p.ids[handle]; ok {
		return id
	}
	if len(p.ids) >= maxCursorShapeCache {
		p.ids = map[uintptr]int{}
		p.shapes = map[int]CursorMessage{}
	}
	shape, err := b.shape(handle)
	if err != nil || !validCursorShape(shape) {
		p.ids[handle] = 0
		return 0
	}
	id := p.nextID
	p.nextID++
	p.ids[handle] = id
	p.shapes[id] = CursorMessage{ID: id, PNG: shape.PNG, HotX: shape.HotX, HotY: shape.HotY, Width: shape.Width, Height: shape.Height}
	return id
}

func validCursorShape(s CursorShape) bool {
	return s.Width > 0 && s.Height > 0 && s.Width <= maxCursorEdge && s.Height <= maxCursorEdge &&
		len(s.PNG) > 0 && len(s.PNG) <= maxCursorPNGBytes &&
		s.HotX >= 0 && s.HotY >= 0 && s.HotX < s.Width && s.HotY < s.Height
}

// pushCursor sends the shape (once per id) and the position (on change). A full outbound buffer drops the update and
// retries on the next poll; cursor traffic must never close a session the way a stalled control reply does.
func (s *ControlSession) pushCursor(cur cursorPos, shape CursorMessage, hasShape bool) {
	if s.cursor.shapes == nil {
		s.cursor.shapes = map[int]struct{}{}
	}
	if cur.ID != 0 && hasShape {
		if _, done := s.cursor.shapes[cur.ID]; !done {
			if !s.trySend(ControlServerMessage{Type: "cursor-shape", Cursor: &shape}) {
				return
			}
			s.cursor.shapes[cur.ID] = struct{}{}
		}
	}
	if s.cursor.sent && s.cursor.last == cur {
		return
	}
	msg := CursorMessage{ID: cur.ID, X: cur.X, Y: cur.Y, Visible: cur.Visible}
	if s.trySend(ControlServerMessage{Type: "cursor", Cursor: &msg}) {
		s.cursor.last, s.cursor.sent = cur, true
	}
}

func (s *ControlSession) trySend(msg ControlServerMessage) bool {
	select {
	case <-s.closed:
		return false
	default:
	}
	// Keep half the buffer for control replies: a full buffer makes send close the session.
	if len(s.out) >= cap(s.out)/2 {
		return false
	}
	select {
	case s.out <- msg:
		return true
	default:
		return false
	}
}

// buildCursorImage turns raw cursor bitmaps into a straight-alpha image.
//
// colorBGRA is the 32-bit top-down color bitmap (nil for monochrome cursors). maskBGRA is the 32-bit top-down AND/XOR
// mask bitmap: for color cursors it is w x h (AND mask); for monochrome cursors it is w x 2h (AND mask on top, XOR
// mask below). A pixel is "set" when its blue byte is non-zero.
//
// shortcut: pixels that invert the background (AND=1, XOR=1) cannot be reproduced client-side, so they become black
// with a white outline, which stays visible on any background; refine if real cursors look wrong.
func buildCursorImage(w, h int, colorBGRA, maskBGRA []byte) (*image.NRGBA, error) {
	if w <= 0 || h <= 0 || w > maxCursorEdge || h > maxCursorEdge {
		return nil, errors.New("cursor size out of range")
	}
	mono := colorBGRA == nil
	maskRows := h
	if mono {
		maskRows = 2 * h
	}
	if len(maskBGRA) < w*maskRows*4 || (!mono && len(colorBGRA) < w*h*4) {
		return nil, errors.New("cursor bitmap too small")
	}
	hasAlpha := false
	for i := 3; !mono && i < w*h*4; i += 4 {
		if colorBGRA[i] != 0 {
			hasAlpha = true
			break
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	invert := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*w + x
			and := maskBGRA[i*4] != 0
			var px color.NRGBA
			switch {
			case !mono && hasAlpha:
				c := colorBGRA[i*4 : i*4+4]
				px = color.NRGBA{R: c[2], G: c[1], B: c[0], A: c[3]}
			case !mono:
				c := colorBGRA[i*4 : i*4+4]
				switch {
				case !and:
					px = color.NRGBA{R: c[2], G: c[1], B: c[0], A: 255}
				case c[0]|c[1]|c[2] != 0:
					invert[i] = true
				}
			default:
				xor := maskBGRA[(h*w+i)*4] != 0
				switch {
				case !and && !xor:
					px = color.NRGBA{A: 255}
				case !and && xor:
					px = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
				case and && xor:
					invert[i] = true
				}
			}
			img.SetNRGBA(x, y, px)
		}
	}
	for i, inv := range invert {
		if inv {
			img.SetNRGBA(i%w, i/w, color.NRGBA{A: 255})
		}
	}
	for i, inv := range invert { // outline pass after all black pixels are in place
		if !inv {
			continue
		}
		x, y := i%w, i/w
		for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			nx, ny := x+d[0], y+d[1]
			if nx >= 0 && ny >= 0 && nx < w && ny < h && img.NRGBAAt(nx, ny).A == 0 {
				img.SetNRGBA(nx, ny, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	return img, nil
}

func encodeCursorShape(img *image.NRGBA, hotX, hotY int) (CursorShape, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return CursorShape{}, err
	}
	if buf.Len() > maxCursorPNGBytes {
		return CursorShape{}, errors.New("cursor PNG too large")
	}
	b := img.Bounds()
	return CursorShape{PNG: buf.Bytes(), HotX: hotX, HotY: hotY, Width: b.Dx(), Height: b.Dy()}, nil
}
