package screen

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func newPerformManager(t *testing.T, allowControl bool) (context.Context, *Manager, *fakeDesktop) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	if allowControl {
		allow := true
		if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &allow}); err != nil {
			t.Fatal(err)
		}
	}
	d := newFakeDesktop()
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
	return ctx, m, d
}

// recordTestScreenshot simulates a Screenshot of a width x height desktop.
func recordTestScreenshot(m *Manager, width, height int) {
	m.SetDesktopSize(width, height)
	shotW, shotH := scaleDimensions(width, height, 1280)
	m.recordScreenshotSize(width, height, shotW, shotH)
}

func TestPerformMapsWithReturnedScreenshotSize(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	// The capturer pre-scaled a 3024x1964 desktop to 1920x1246, so Screenshot reports 1280x830
	// while scaleDimensions(3024, 1964, 1280) would give 1280x831.
	frame := Frame{JPEG: solidJPEG(t, 1920, 1246), Width: 3024, Height: 1964}
	m.SetNative(fakeSingleFrameCapture(frame), func() (DesktopSession, error) { return d, nil })
	_, w, h, err := m.Screenshot(ctx, 1280)
	if err != nil {
		t.Fatal(err)
	}
	if w != 1280 || h != 830 {
		t.Fatalf("size = %dx%d, want 1280x830", w, h)
	}

	if err := m.Perform(ctx, Action{Kind: "click", X: intp(0), Y: intp(h)}, 1280); err == nil {
		t.Fatal("y equal to the reported height must be out of range")
	}
	if err := m.Perform(ctx, Action{Kind: "click", X: intp(0), Y: intp(h - 1)}, 1280); err != nil {
		t.Fatal(err)
	}
	got := d.snapshotInputs()
	if len(got) != 3 || got[0].Y != float64(h-1)/float64(h) {
		t.Fatalf("inputs = %+v", got)
	}
}

func TestPerformReportsScreenViewDisabled(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)
	if err := m.SetAllowed(false); err != nil {
		t.Fatal(err)
	}

	err := m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280)
	if !errors.Is(err, ErrScreenViewDisabled) || err.Error() != "Screen view is disabled on this computer." {
		t.Fatalf("err = %v", err)
	}
	if got := d.snapshotInputs(); len(got) != 0 {
		t.Fatalf("inputs applied: %+v", got)
	}
}

func TestPerformReportsUnsupportedPlatform(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, err := New(ctx, t.TempDir(), false, nil)
	if err != nil {
		t.Fatal(err)
	}

	err = m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280)
	if !errors.Is(err, ErrUnavailable) || err.Error() != "Screen tools are not available on this computer." {
		t.Fatalf("err = %v", err)
	}
}

func intp(v int) *int { return &v }

func TestPerformRejectsMissingCoordinates(t *testing.T) {
	const pointerMsg = "x and y are required for this action."
	const dragMsg = "x, y, x2 and y2 are required for drag."
	cases := []struct {
		name    string
		action  Action
		wantMsg string
	}{
		{"click without x", Action{Kind: "click", Y: intp(5)}, pointerMsg},
		{"click without y", Action{Kind: "click", X: intp(5)}, pointerMsg},
		{"double_click without coordinates", Action{Kind: "double_click"}, pointerMsg},
		{"move without coordinates", Action{Kind: "move"}, pointerMsg},
		{"scroll without x", Action{Kind: "scroll", Y: intp(5), DY: 1}, pointerMsg},
		{"drag without x2", Action{Kind: "drag", X: intp(0), Y: intp(0), Y2: intp(5)}, dragMsg},
		{"drag without y2", Action{Kind: "drag", X: intp(0), Y: intp(0), X2: intp(5)}, dragMsg},
		{"drag without start", Action{Kind: "drag", X2: intp(5), Y2: intp(5)}, dragMsg},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, m, d := newPerformManager(t, true)
			recordTestScreenshot(m, 1920, 1080)

			err := m.Perform(ctx, tc.action, 1280)
			if err == nil || err.Error() != tc.wantMsg {
				t.Fatalf("err = %v, want %q", err, tc.wantMsg)
			}
			if got := d.snapshotInputs(); len(got) != 0 {
				t.Fatalf("inputs applied: %+v", got)
			}
		})
	}
}

func TestPerformKeyAndTypeNeedNoCoordinates(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "type", Text: "hi"}, 1280); err != nil {
		t.Fatal(err)
	}
	if err := m.Perform(ctx, Action{Kind: "key", Keys: []string{"KeyA"}}, 1280); err != nil {
		t.Fatal(err)
	}
	if got := d.snapshotInputs(); len(got) != 3 {
		t.Fatalf("inputs = %+v", got)
	}
}

func TestPerformClickMapsScreenshotPixels(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "click", X: intp(640), Y: intp(360)}, 1280); err != nil {
		t.Fatal(err)
	}

	got := d.snapshotInputs()
	wantKinds := []string{"move", "down", "up"}
	if len(got) != len(wantKinds) {
		t.Fatalf("inputs = %+v", got)
	}
	for i, in := range got {
		if in.Type != "pointer" || in.Kind != wantKinds[i] || in.X != 0.5 || in.Y != 0.5 ||
			in.Button != 0 || in.Width != 1920 || in.Height != 1080 {
			t.Fatalf("input %d = %+v", i, in)
		}
	}
}

func TestPerformKeyComboReleasesInReverse(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "key", Keys: []string{"ControlLeft", "KeyC"}}, 1280); err != nil {
		t.Fatal(err)
	}

	want := []Input{
		{Type: "key", Code: "ControlLeft", Down: true},
		{Type: "key", Code: "KeyC", Down: true},
		{Type: "key", Code: "KeyC", Down: false},
		{Type: "key", Code: "ControlLeft", Down: false},
	}
	got := d.snapshotInputs()
	if len(got) != len(want) {
		t.Fatalf("inputs = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("input %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestPerformRejectsUnknownKeyBeforeSending(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "key", Keys: []string{"ControlLeft", "Nope"}}, 1280); err == nil {
		t.Fatal("expected error for unknown key")
	}
	if got := d.snapshotInputs(); len(got) != 0 {
		t.Fatalf("inputs applied: %+v", got)
	}
}

func TestPerformDragAndScroll(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "drag", X: intp(0), Y: intp(0), X2: intp(640), Y2: intp(360)}, 1280); err != nil {
		t.Fatal(err)
	}
	want := []Input{
		{Type: "pointer", Kind: "move", X: 0, Y: 0, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "down", X: 0, Y: 0, Button: 0, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "move", X: 0.5, Y: 0.5, Width: 1920, Height: 1080},
		{Type: "pointer", Kind: "up", X: 0.5, Y: 0.5, Button: 0, Width: 1920, Height: 1080},
	}
	got := d.snapshotInputs()
	if len(got) != len(want) {
		t.Fatalf("drag inputs = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("drag input %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	if err := m.Perform(ctx, Action{Kind: "scroll", X: intp(640), Y: intp(360), DY: 3}, 1280); err != nil {
		t.Fatal(err)
	}
	got = d.snapshotInputs()[len(want):]
	if len(got) != 1 {
		t.Fatalf("scroll inputs = %+v", got)
	}
	if in := got[0]; in.Type != "wheel" || in.DY != 360 || in.DX != 0 || in.X != 0.5 || in.Y != 0.5 ||
		in.Width != 1920 || in.Height != 1080 {
		t.Fatalf("scroll input = %+v", in)
	}
}

func TestPerformRejectsOutOfRange(t *testing.T) {
	// A 1920x1080 desktop scaled to maxEdge 1280 gives a 1280x720 screenshot.
	cases := []struct {
		name   string
		action Action
	}{
		{"x equals width", Action{Kind: "click", X: intp(1280), Y: intp(0)}},
		{"y equals height", Action{Kind: "click", X: intp(0), Y: intp(720)}},
		{"negative x", Action{Kind: "click", X: intp(-1), Y: intp(0)}},
		{"negative y", Action{Kind: "click", X: intp(0), Y: intp(-1)}},
		{"drag end x equals width", Action{Kind: "drag", X: intp(0), Y: intp(0), X2: intp(1280), Y2: intp(0)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, m, d := newPerformManager(t, true)
			recordTestScreenshot(m, 1920, 1080)

			if err := m.Perform(ctx, tc.action, 1280); err == nil {
				t.Fatal("expected out-of-range error")
			}
			if got := d.snapshotInputs(); len(got) != 0 {
				t.Fatalf("inputs applied: %+v", got)
			}
		})
	}
}

func TestPerformNeedsScreenshot(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	// A live viewer knows the desktop size, but no screenshot has been taken.
	m.SetDesktopSize(1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280); !errors.Is(err, ErrNoScreenshot) {
		t.Fatalf("err = %v, want ErrNoScreenshot", err)
	}
	if got := d.snapshotInputs(); len(got) != 0 {
		t.Fatalf("inputs applied: %+v", got)
	}
}

func TestPerformStaleAfterResolutionChange(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)
	m.SetDesktopSize(2560, 1440)

	if err := m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280); !errors.Is(err, ErrStaleScreen) {
		t.Fatalf("err = %v, want ErrStaleScreen", err)
	}
	if got := d.snapshotInputs(); len(got) != 0 {
		t.Fatalf("inputs applied: %+v", got)
	}
}

func TestPerformCancelledContextReleasesLease(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)
	performCtx, cancelPerform := context.WithCancel(ctx)
	defer cancelPerform()
	entered := make(chan struct{})
	var once sync.Once
	d.applyHook = func(Input) {
		once.Do(func() {
			close(entered)
			<-performCtx.Done()
		})
	}
	go func() {
		<-entered
		cancelPerform()
	}()

	if err := m.Perform(performCtx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if rel, _, _, _ := d.counts(); rel < 1 {
		t.Fatalf("releases = %d, want >= 1", rel)
	}

	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s) // hello
	if err := s.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s); msg.Type != "control" || msg.State != "granted" {
		t.Fatalf("acquire after cancelled Perform = %+v", msg)
	}
}

func TestPerformBusyWhenSomeoneControls(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)
	other, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_ = readControlMsg(t, other) // hello
	if err := other.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, other); msg.Type != "control" || msg.State != "granted" {
		t.Fatalf("other acquire = %+v", msg)
	}

	if err := m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280); !errors.Is(err, ErrControlBusy) {
		t.Fatalf("err = %v, want ErrControlBusy", err)
	}

	m.mu.Lock()
	holder, lease := m.controller, other.lease
	m.mu.Unlock()
	if holder != other || lease == nil || lease.isRevoked() {
		t.Fatal("other session lost control")
	}
	if got := d.snapshotInputs(); len(got) != 0 {
		t.Fatalf("inputs applied: %+v", got)
	}
}

func TestPerformControlDisabled(t *testing.T) {
	ctx, m, _ := newPerformManager(t, false)
	recordTestScreenshot(m, 1920, 1080)

	err := m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280)
	if err == nil || err.Error() != "Screen control is disabled on this computer." {
		t.Fatalf("err = %v", err)
	}
}

func TestPerformReleasesLease(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)

	if err := m.Perform(ctx, Action{Kind: "type", Text: "hello"}, 1280); err != nil {
		t.Fatal(err)
	}
	if rel, _, _, _ := d.counts(); rel < 1 {
		t.Fatalf("releases = %d, want >= 1", rel)
	}

	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s) // hello
	if err := s.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s); msg.Type != "control" || msg.State != "granted" {
		t.Fatalf("acquire after Perform = %+v", msg)
	}
}

func TestPerformReturnsInputFailureWithoutHanging(t *testing.T) {
	ctx, m, d := newPerformManager(t, true)
	recordTestScreenshot(m, 1920, 1080)
	d.applyErr = errors.New("native input failed")

	err := m.Perform(ctx, Action{Kind: "click", X: intp(1), Y: intp(1)}, 1280)
	if err == nil || err.Error() != "native input failed" {
		t.Fatalf("err = %v", err)
	}
}
