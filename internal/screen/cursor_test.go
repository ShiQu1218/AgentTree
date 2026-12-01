package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
	"time"
)

type fakeCursorBackend struct {
	mu        sync.Mutex
	smp       CursorSample
	shapes    map[uintptr]CursorShape
	converted map[uintptr]int
	begun     int
	ended     int
}

func newFakeCursorBackend() *fakeCursorBackend {
	return &fakeCursorBackend{
		shapes:    map[uintptr]CursorShape{1: {PNG: []byte("arrow"), HotX: 1, HotY: 2, Width: 16, Height: 16}, 2: {PNG: []byte("beam"), HotX: 4, HotY: 8, Width: 8, Height: 16}},
		converted: map[uintptr]int{},
		smp:       CursorSample{Handle: 1, PX: 500, PY: 250, Visible: true},
	}
}

func (f *fakeCursorBackend) set(s CursorSample) { f.mu.Lock(); f.smp = s; f.mu.Unlock() }
func (f *fakeCursorBackend) begin() func() {
	f.mu.Lock()
	f.begun++
	f.mu.Unlock()
	return func() { f.mu.Lock(); f.ended++; f.mu.Unlock() }
}
func (f *fakeCursorBackend) sample() (CursorSample, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.smp, true
}
func (f *fakeCursorBackend) shape(h uintptr) (CursorShape, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.converted[h]++
	s, ok := f.shapes[h]
	if !ok {
		return CursorShape{}, errors.New("no such cursor")
	}
	return s, nil
}

// fakeClock hands the poller a tick channel the test drives by hand.
type fakeClock struct {
	ticks   chan time.Time
	stopped chan struct{}
}

func newFakeClock() *fakeClock {
	return &fakeClock{ticks: make(chan time.Time), stopped: make(chan struct{})}
}
func (c *fakeClock) ticker(time.Duration) (<-chan time.Time, func()) {
	return c.ticks, func() { close(c.stopped) }
}

func newCursorManager(t *testing.T, b cursorBackend) (*Manager, *fakeClock) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, err := New(ctx, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	m.setCursorBackend(b, clock.ticker)
	m.SetDisplays(func() []Display { return []Display{{Index: 0, Width: 1000, Height: 1000, Primary: true}} }, nil)
	return m, clock
}

func drainCursor(s *ControlSession) []ControlServerMessage {
	var out []ControlServerMessage
	for {
		select {
		case msg := <-s.Messages():
			if msg.Type == "cursor" || msg.Type == "cursor-shape" {
				out = append(out, msg)
			}
		default:
			return out
		}
	}
}

// pollOnce runs one poll synchronously, so tests do not depend on the ticker goroutine.
func pollOnce(t *testing.T, m *Manager, b cursorBackend) {
	t.Helper()
	m.mu.Lock()
	p := m.cursor
	m.mu.Unlock()
	if p == nil {
		t.Fatal("cursor poller is not running")
	}
	m.pollCursor(p, b)
}

func types(msgs []ControlServerMessage) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.Type)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestCursorSendsShapeOnceThenOnlyChanges(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	s, err := m.OpenControl(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	pollOnce(t, m, b)
	got := drainCursor(s)
	if !equalStrings(types(got), []string{"cursor-shape", "cursor"}) {
		t.Fatalf("first poll = %v", types(got))
	}
	if got[0].Cursor.ID != 1 || got[0].Cursor.HotX != 1 || got[1].Cursor.ID != 1 || got[1].Cursor.X != 0.5 || !got[1].Cursor.Visible {
		t.Fatalf("unexpected first messages %+v %+v", got[0].Cursor, got[1].Cursor)
	}

	pollOnce(t, m, b)
	if got := drainCursor(s); len(got) != 0 {
		t.Fatalf("unchanged cursor produced %v", types(got))
	}

	b.set(CursorSample{Handle: 1, PX: 600, PY: 250, Visible: true})
	pollOnce(t, m, b)
	if got := drainCursor(s); !equalStrings(types(got), []string{"cursor"}) || got[0].Cursor.X != 0.6 {
		t.Fatalf("move produced %+v", got)
	}

	b.set(CursorSample{Handle: 2, PX: 600, PY: 250, Visible: true})
	pollOnce(t, m, b)
	if got := drainCursor(s); !equalStrings(types(got), []string{"cursor-shape", "cursor"}) || got[0].Cursor.ID != 2 {
		t.Fatalf("shape change produced %+v", got)
	}

	b.set(CursorSample{Handle: 1, PX: 600, PY: 250, Visible: true})
	pollOnce(t, m, b)
	if got := drainCursor(s); !equalStrings(types(got), []string{"cursor"}) || got[0].Cursor.ID != 1 {
		t.Fatalf("returning to a known shape resent it: %+v", got)
	}
	if b.converted[1] != 1 || b.converted[2] != 1 {
		t.Fatalf("shapes converted more than once: %v", b.converted)
	}
}

func TestCursorHiddenSendsOnceAndIgnoresPosition(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	s, _ := m.OpenControl(context.Background())
	defer s.Close()
	pollOnce(t, m, b)
	drainCursor(s)

	b.set(CursorSample{Handle: 1, PX: 100, PY: 100, Visible: false})
	pollOnce(t, m, b)
	got := drainCursor(s)
	if len(got) != 1 || got[0].Cursor.Visible {
		t.Fatalf("hide produced %+v", got)
	}
	b.set(CursorSample{Handle: 1, PX: 900, PY: 900, Visible: false})
	pollOnce(t, m, b)
	if got := drainCursor(s); len(got) != 0 {
		t.Fatalf("hidden cursor movement produced %v", types(got))
	}
}

func TestCursorBroadcastsToEverySessionAndNewSessionGetsCurrentShape(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	first, _ := m.OpenControl(context.Background())
	defer first.Close()
	pollOnce(t, m, b)
	drainCursor(first)

	second, _ := m.OpenControl(context.Background())
	defer second.Close()
	pollOnce(t, m, b)
	if got := drainCursor(second); !equalStrings(types(got), []string{"cursor-shape", "cursor"}) {
		t.Fatalf("late session got %v", types(got))
	}
	if got := drainCursor(first); len(got) != 0 {
		t.Fatalf("early session was resent %v", types(got))
	}
	b.set(CursorSample{Handle: 1, PX: 700, PY: 700, Visible: true})
	pollOnce(t, m, b)
	if len(drainCursor(first)) != 1 || len(drainCursor(second)) != 1 {
		t.Fatal("move did not reach both sessions")
	}
}

func TestCursorFailedShapeSendsIDZeroAndIsNotRetried(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	s, _ := m.OpenControl(context.Background())
	defer s.Close()
	b.set(CursorSample{Handle: 99, PX: 200, PY: 200, Visible: true})
	pollOnce(t, m, b)
	pollOnce(t, m, b)
	got := drainCursor(s)
	if !equalStrings(types(got), []string{"cursor"}) || got[0].Cursor.ID != 0 || !got[0].Cursor.Visible {
		t.Fatalf("unconvertible shape produced %+v", got)
	}
	if b.converted[99] != 1 {
		t.Fatalf("failed shape converted %d times", b.converted[99])
	}
}

func TestCursorRejectsOversizedShape(t *testing.T) {
	b := newFakeCursorBackend()
	b.shapes[5] = CursorShape{PNG: []byte("x"), Width: maxCursorEdge + 1, Height: 4}
	m, _ := newCursorManager(t, b)
	s, _ := m.OpenControl(context.Background())
	defer s.Close()
	b.set(CursorSample{Handle: 5, Visible: true})
	pollOnce(t, m, b)
	for _, msg := range drainCursor(s) {
		if msg.Type == "cursor-shape" {
			t.Fatal("oversized shape was sent")
		}
	}
}

func TestCursorPollerFollowsSessionLifetime(t *testing.T) {
	b := newFakeCursorBackend()
	m, clock := newCursorManager(t, b)

	internal, err := m.openControl(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	running := m.cursor != nil
	m.mu.Unlock()
	if running {
		t.Fatal("a session that does not want the cursor started the poller")
	}
	internal.Close()

	s, _ := m.OpenControl(context.Background())
	select {
	case clock.ticks <- time.Now():
	case <-time.After(time.Second):
		t.Fatal("poller did not consume a tick")
	}
	deadline := time.After(time.Second)
	for len(s.Messages()) < 3 { // hello, shape, cursor
		select {
		case <-deadline:
			t.Fatalf("no cursor messages after tick, have %d", len(s.Messages()))
		case <-time.After(time.Millisecond):
		}
	}
	s.Close()
	select {
	case <-clock.stopped:
	case <-time.After(time.Second):
		t.Fatal("poller kept running with no sessions")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.begun != 1 {
		t.Fatalf("begin called %d times", b.begun)
	}
}

func TestCursorDroppedUpdatesRetryAndNeverCloseSession(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	s, _ := m.OpenControl(context.Background())
	defer s.Close()
	for len(s.out) < cap(s.out) { // fill the outbound buffer
		s.out <- ControlServerMessage{Type: "ack"}
	}
	pollOnce(t, m, b)
	select {
	case <-s.Done():
		t.Fatal("cursor traffic closed a backed-up session")
	default:
	}
	for len(s.out) > 0 {
		<-s.out
	}
	pollOnce(t, m, b)
	if got := drainCursor(s); !equalStrings(types(got), []string{"cursor-shape", "cursor"}) {
		t.Fatalf("dropped updates were not retried: %v", types(got))
	}
}

func TestCursorTrafficLeavesRoomForControlReplies(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	s, _ := m.OpenControl(context.Background())
	defer s.Close()
	for len(s.out) < cap(s.out)/2 {
		s.out <- ControlServerMessage{Type: "ack"}
	}
	pollOnce(t, m, b)
	if len(s.out) != cap(s.out)/2 {
		t.Fatalf("cursor updates filled the reserved half: %d/%d", len(s.out), cap(s.out))
	}
	s.sendControl("released")
	select {
	case <-s.Done():
		t.Fatal("a control reply closed a session backed up by cursor traffic")
	default:
	}
}

func TestCursorMessageJSON(t *testing.T) {
	raw, _ := json.Marshal(ControlServerMessage{Type: "cursor", Cursor: &CursorMessage{ID: 3, X: 0.5, Y: 0.25, Visible: true}})
	if string(raw) != `{"type":"cursor","id":3,"x":0.5,"y":0.25,"visible":true}` {
		t.Fatalf("cursor JSON = %s", raw)
	}
	raw, _ = json.Marshal(ControlServerMessage{Type: "cursor-shape", Cursor: &CursorMessage{ID: 3, PNG: []byte("abc"), HotX: 1, HotY: 2, Width: 8, Height: 9}})
	if string(raw) != `{"type":"cursor-shape","id":3,"png":"YWJj","hotX":1,"hotY":2,"width":8,"height":9}` {
		t.Fatalf("cursor-shape JSON = %s", raw)
	}
	raw, _ = json.Marshal(ControlServerMessage{Type: "ack", ID: "x1"})
	if string(raw) != `{"type":"ack","id":"x1"}` {
		t.Fatalf("ack JSON = %s", raw)
	}
}

func bgra(w, h int, px func(x, y int) [4]byte) []byte {
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := px(x, y)
			copy(out[(y*w+x)*4:], p[:])
		}
	}
	return out
}

func TestBuildCursorImageMonochromeMasks(t *testing.T) {
	// 4x1 cursor: [black, white, transparent, invert]; the mask bitmap is 4x2 (AND row, then XOR row).
	andRow := [4]bool{false, false, true, true}
	xorRow := [4]bool{false, true, false, true}
	mask := bgra(4, 2, func(x, y int) [4]byte {
		set := andRow[x]
		if y == 1 {
			set = xorRow[x]
		}
		if set {
			return [4]byte{255, 255, 255, 0}
		}
		return [4]byte{}
	})
	img, err := buildCursorImage(4, 1, nil, mask)
	if err != nil {
		t.Fatal(err)
	}
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	// Pixel 2 is transparent but borders the invert pixel, so it gets the white outline.
	want := []color.NRGBA{{A: 255}, white, white, {A: 255}}
	for x, w := range want {
		if got := img.NRGBAAt(x, 0); got != w {
			t.Fatalf("pixel %d = %+v, want %+v", x, got, w)
		}
	}
}

func TestBuildCursorImageAlphaAndLegacyColor(t *testing.T) {
	colorPx := bgra(2, 1, func(x, y int) [4]byte { return [4]byte{10, 20, 30, byte(100 * (x + 1))} })
	mask := bgra(2, 1, func(x, y int) [4]byte { return [4]byte{255, 255, 255, 0} }) // ignored when alpha is present
	img, err := buildCursorImage(2, 1, colorPx, mask)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.NRGBAAt(1, 0); got != (color.NRGBA{R: 30, G: 20, B: 10, A: 200}) {
		t.Fatalf("alpha pixel = %+v", got)
	}

	// Legacy color cursor without alpha: the AND mask decides transparency.
	legacy := bgra(2, 1, func(x, y int) [4]byte { return [4]byte{10, 20, 30, 0} })
	andMask := bgra(2, 1, func(x, y int) [4]byte {
		if x == 1 {
			return [4]byte{255, 255, 255, 0}
		}
		return [4]byte{}
	})
	img, err = buildCursorImage(2, 1, legacy, andMask)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.NRGBAAt(0, 0); got != (color.NRGBA{R: 30, G: 20, B: 10, A: 255}) {
		t.Fatalf("opaque legacy pixel = %+v", got)
	}
}

func TestBuildCursorImageRejectsBadInput(t *testing.T) {
	if _, err := buildCursorImage(maxCursorEdge+1, 1, nil, nil); err == nil {
		t.Fatal("oversized cursor accepted")
	}
	if _, err := buildCursorImage(4, 4, nil, make([]byte, 8)); err == nil {
		t.Fatal("short mask accepted")
	}
}

func TestEncodeCursorShapeIsDecodablePNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3, 5))
	shape, err := encodeCursorShape(img, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := png.Decode(bytes.NewReader(shape.PNG))
	if err != nil || dec.Bounds().Dx() != 3 || dec.Bounds().Dy() != 5 || shape.Width != 3 || shape.Height != 5 || shape.HotX != 1 {
		t.Fatalf("shape %+v decoded %v err %v", shape, dec.Bounds(), err)
	}
}

func TestCursorPositionIsRelativeToEachSessionsDisplay(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	m.SetDisplays(func() []Display {
		return []Display{
			{Index: 0, Name: "primary", X: 0, Y: 0, Width: 1000, Height: 1000, Primary: true},
			{Index: 1, Name: "left", X: -800, Y: 0, Width: 800, Height: 600},
		}
	}, nil)
	onPrimary, _ := m.OpenControl(context.Background())
	defer onPrimary.Close()
	onLeft, _ := m.OpenControl(context.Background())
	defer onLeft.Close()
	if err := onLeft.HandleJSON([]byte(`{"type":"display","index":1}`)); err != nil {
		t.Fatal(err)
	}

	last := func(s *ControlSession) *CursorMessage {
		t.Helper()
		var cur *CursorMessage
		for _, msg := range drainCursor(s) {
			if msg.Type == "cursor" {
				cur = msg.Cursor
			}
		}
		return cur
	}
	check := func(name string, s *ControlSession, visible bool, x, y float64) {
		t.Helper()
		got := last(s)
		if got == nil || got.Visible != visible || got.X != x || got.Y != y {
			t.Fatalf("%s: cursor = %+v, want visible=%v at (%v,%v)", name, got, visible, x, y)
		}
	}

	b.set(CursorSample{Handle: 1, PX: 500, PY: 250, Visible: true})
	pollOnce(t, m, b)
	check("primary session, cursor on primary", onPrimary, true, 0.5, 0.25)
	check("left session, cursor on primary", onLeft, false, 0, 0)

	// The cursor crosses to the negative-origin monitor: its session now sees it, the primary session does not.
	b.set(CursorSample{Handle: 1, PX: -400, PY: 300, Visible: true})
	pollOnce(t, m, b)
	check("primary session, cursor on left", onPrimary, false, 0, 0)
	check("left session, cursor on left", onLeft, true, 0.5, 0.5)

	// Switching the session's display re-targets the very next update without any cursor movement.
	if err := onPrimary.HandleJSON([]byte(`{"type":"display","index":1}`)); err != nil {
		t.Fatal(err)
	}
	pollOnce(t, m, b)
	check("primary session after switching to left", onPrimary, true, 0.5, 0.5)

	// A cursor outside every monitor is hidden for everyone.
	b.set(CursorSample{Handle: 1, PX: 5000, PY: 5000, Visible: true})
	pollOnce(t, m, b)
	check("offscreen for first", onPrimary, false, 0, 0)
	check("offscreen for second", onLeft, false, 0, 0)
}

func TestCursorPollEnumeratesDisplaysOutsideManagerLock(t *testing.T) {
	b := newFakeCursorBackend()
	m, _ := newCursorManager(t, b)
	heldLock := false
	m.SetDisplays(func() []Display {
		if m.mu.TryLock() {
			m.mu.Unlock()
		} else {
			heldLock = true
		}
		return []Display{{Index: 0, Width: 1000, Height: 1000, Primary: true}}
	}, nil)
	s, _ := m.OpenControl(context.Background())
	defer s.Close()
	b.set(CursorSample{Handle: 1, PX: 500, PY: 250, Visible: true})
	heldLock = false // opening the session lists displays under the lock; only the poll matters
	pollOnce(t, m, b)
	if heldLock {
		t.Fatal("pollCursor enumerated displays while holding m.mu")
	}
}

func TestCursorOnDisplayEdges(t *testing.T) {
	ds := []Display{{Index: 0, X: -100, Y: -50, Width: 100, Height: 50, Primary: true}}
	if got := cursorOnDisplay(CursorSample{PX: -100, PY: -50, Visible: true}, 4, ds, 0); !got.Visible || got.X != 0 || got.Y != 0 || got.ID != 4 {
		t.Fatalf("top-left = %+v", got)
	}
	// The right and bottom edges belong to the neighbouring monitor.
	if got := cursorOnDisplay(CursorSample{PX: 0, PY: -10, Visible: true}, 4, ds, 0); got.Visible {
		t.Fatalf("right edge = %+v", got)
	}
	if got := cursorOnDisplay(CursorSample{PX: -50, PY: -25, Visible: false}, 4, ds, 0); got != (cursorPos{}) {
		t.Fatalf("hidden = %+v", got)
	}
	if got := cursorOnDisplay(CursorSample{PX: -50, PY: -25, Visible: true}, 4, ds, 3); got.Visible {
		t.Fatalf("unknown display = %+v", got)
	}
}
