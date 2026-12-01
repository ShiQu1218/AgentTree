package screen

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func receive(t *testing.T, ch <-chan []byte) []byte {
	t.Helper()
	select {
	case b := <-ch:
		return b
	case <-time.After(time.Second):
		t.Fatal("frame timeout")
		return nil
	}
}

func receiveFrame(t *testing.T, ch <-chan Frame) Frame {
	t.Helper()
	select {
	case f := <-ch:
		return f
	case <-time.After(time.Second):
		t.Fatal("frame timeout")
		return Frame{}
	}
}

func TestViewersShareCaptureAndLatestFrame(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan []byte)
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	m, err := New(ctx, t.TempDir(), true, func(ctx context.Context) <-chan []byte {
		started <- struct{}{}
		out := make(chan []byte)
		go func() {
			defer close(out)
			defer func() { stopped <- struct{}{} }()
			for {
				select {
				case <-ctx.Done():
					return
				case b := <-frames:
					select {
					case out <- b:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		return out
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
		t.Fatal("capture started without viewers")
	default:
	}
	a, leaveA, err := m.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer leaveA()
	<-started
	b, leaveB, err := m.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer leaveB()
	for _, frame := range []string{"one", "two", "three"} {
		frames <- []byte(frame)
		if got := string(receive(t, a)); got != frame {
			t.Fatalf("got %q", got)
		}
	}
	if got := string(receive(t, b)); got != "three" {
		t.Fatalf("slow viewer got %q", got)
	}
	c, leaveC, err := m.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(receive(t, c)); got != "three" {
		t.Fatalf("new viewer got %q", got)
	}
	leaveC()
	frames <- []byte("three")
	// A subsequent distinct frame synchronizes delivery after the identical one was skipped.
	frames <- []byte("four")
	if got := string(receive(t, a)); got != "four" {
		t.Fatalf("duplicate frame delivered: %q", got)
	}
	leaveA()
	select {
	case <-stopped:
		t.Fatal("stopped with a viewer still attached")
	default:
	}
	leaveB()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("capture did not stop")
	}
	select {
	case <-started:
		t.Fatal("started a second capture")
	default:
	}
}

func TestSettingPersistsRevokesAndFailsClosed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	m, err := New(ctx, dir, true, func(ctx context.Context) <-chan []byte {
		ch := make(chan []byte)
		go func() { <-ctx.Done(); close(ch) }()
		return ch
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, leave, err := m.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	if err := m.SetAllowed(false); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-ch; ok {
		t.Fatal("viewer was not disconnected")
	}
	if _, _, err := m.Subscribe(); err != ErrUnavailable {
		t.Fatalf("disabled subscribe: %v", err)
	}
	if _, ok := m.computer("self").Outputs["screen"]; ok {
		t.Fatal("disabled computer still offers screen")
	}
	if string(m.computer("self").Outputs["host"]) != `{"machine":"self"}` {
		t.Fatal("lost host offer")
	}
	reloaded, err := New(ctx, dir, true, Capture)
	if err != nil || reloaded.Allowed() {
		t.Fatalf("reload: %v", err)
	}
	if err := m.SetAllowed(true); err != nil {
		t.Fatal(err)
	}
	var offer struct {
		Supported     bool `json:"supported"`
		RemoteDesktop int  `json:"remoteDesktop"`
	}
	if err := json.Unmarshal(m.computer("self").Outputs["screen"], &offer); err != nil || !offer.Supported || offer.RemoteDesktop != 1 {
		t.Fatalf("screen offer: %+v (%v)", offer, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "screen-settings.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(ctx, dir, true, Capture); err == nil {
		t.Fatal("invalid settings must not silently enable screen")
	}
}

func TestUnsupportedAndFailedSave(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), false, Capture)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Subscribe(); err != ErrUnavailable {
		t.Fatal("unsupported capture accepted")
	}
	m.path = filepath.Join(t.TempDir(), "missing", "settings.json")
	if err := m.SetAllowed(false); err == nil || !m.Allowed() {
		t.Fatal("failed save changed live permission")
	}
}

func TestRapidReconnectWaitsForPreviousCapture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	defer close(release)
	m, err := New(ctx, t.TempDir(), true, func(ctx context.Context) <-chan []byte {
		started <- struct{}{}
		out := make(chan []byte)
		go func() { <-ctx.Done(); <-release; close(out) }()
		return out
	})
	if err != nil {
		t.Fatal(err)
	}
	_, leave1, _ := m.Subscribe()
	<-started
	leave1()
	_, leave2, _ := m.Subscribe()
	leave2()
	_, leave3, _ := m.Subscribe()
	defer leave3()
	select {
	case <-started:
		t.Fatal("overlapping capture during reconnect")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestSettingPublishesInPermissionOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	published := make(chan bool, 2)
	m.changed = func() {
		if !m.allowed {
			close(entered)
			<-release
		}
		_, offered := m.computerLocked("self").Outputs["screen"]
		published <- offered
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- m.SetAllowed(false) }()
	<-entered
	go func() { second <- m.SetAllowed(true) }()
	select {
	case <-second:
		close(release)
		t.Fatal("setting overtook an unfinished publication")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if <-published || !<-published || !m.Allowed() {
		t.Fatal("published screen offers out of permission order")
	}
}

func TestSettingsMigrationPartialPatchAndFailedSave(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()

	// Legacy file with only allowScreenView must load with new permissions defaulting to false.
	if err := os.WriteFile(filepath.Join(dir, "screen-settings.json"), []byte(`{"allowScreenView":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(ctx, dir, true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Settings(); !got.AllowScreenView || got.AllowScreenControl || got.AllowClipboard {
		t.Fatalf("migrated settings = %+v", got)
	}

	// Partial update of allowScreenControl preserves allowScreenView and allowClipboard.
	tr := true
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &tr}); err != nil {
		t.Fatal(err)
	}
	if got := m.Settings(); !got.AllowScreenView || !got.AllowScreenControl || got.AllowClipboard {
		t.Fatalf("after control patch = %+v", got)
	}

	// Partial update of allowClipboard preserves allowScreenView and allowScreenControl.
	if err := m.UpdateSettings(SettingsPatch{AllowClipboard: &tr}); err != nil {
		t.Fatal(err)
	}
	if got := m.Settings(); !got.AllowScreenView || !got.AllowScreenControl || !got.AllowClipboard {
		t.Fatalf("after clipboard patch = %+v", got)
	}

	// Reload from disk verifies persistence of all three fields.
	reloaded, err := New(ctx, dir, true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Settings(); !got.AllowScreenView || !got.AllowScreenControl || !got.AllowClipboard {
		t.Fatalf("reloaded settings = %+v", got)
	}

	// Failed save does not mutate in-memory settings.
	m.path = filepath.Join(t.TempDir(), "missing", "screen-settings.json")
	fl := false
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &fl}); err == nil {
		t.Fatal("expected save failure")
	}
	if got := m.Settings(); !got.AllowScreenControl || !got.AllowClipboard {
		t.Fatalf("failed save mutated memory: %+v", got)
	}
}

func TestSubscribeFramesAndLegacyViewersShareCapture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inFrames := make(chan Frame)
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	m, err := New(ctx, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.SetNative(func(ctx context.Context) <-chan Frame {
		started <- struct{}{}
		out := make(chan Frame)
		go func() {
			defer close(out)
			defer func() { stopped <- struct{}{} }()
			for {
				select {
				case <-ctx.Done():
					return
				case f := <-inFrames:
					select {
					case out <- f:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		return out
	}, nil)

	streamCh, leaveStream, err := m.SubscribeFrames()
	if err != nil {
		t.Fatal(err)
	}
	<-started
	legacyCh, leaveLegacy, err := m.Subscribe()
	if err != nil {
		t.Fatal(err)
	}

	inFrames <- Frame{JPEG: []byte("f1"), Width: 2560, Height: 1440}
	if got := receiveFrame(t, streamCh); string(got.JPEG) != "f1" || got.Width != 2560 || got.Height != 1440 {
		t.Fatalf("stream viewer got %+v", got)
	}
	if got := string(receive(t, legacyCh)); got != "f1" {
		t.Fatalf("legacy viewer got %q", got)
	}

	// Late subscriber receives latest Frame immediately.
	lateCh, leaveLate, err := m.SubscribeFrames()
	if err != nil {
		t.Fatal(err)
	}
	if got := receiveFrame(t, lateCh); string(got.JPEG) != "f1" || got.Width != 2560 || got.Height != 1440 {
		t.Fatalf("late stream viewer got %+v", got)
	}
	leaveLate()
	leaveStream()
	select {
	case <-stopped:
		t.Fatal("capture stopped while legacy viewer still attached")
	default:
	}
	leaveLegacy()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("capture did not stop after last viewer left")
	}
}

func TestCaptureEndingKeepsVideoAndControl(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	m.SetNative(func(ctx context.Context) <-chan Frame {
		out := make(chan Frame)
		go func() {
			defer close(out) // the capture fails right after its first frame
			select {
			case out <- Frame{JPEG: []byte("one"), Width: 10, Height: 10}:
			case <-ctx.Done():
			}
			close(ended)
		}()
		return out
	}, func() (DesktopSession, error) { return newFakeDesktop(), nil })
	tr := true
	_ = m.UpdateSettings(SettingsPatch{AllowScreenControl: &tr})
	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s)
	_ = s.HandleJSON([]byte(`{"type":"acquire"}`))
	_ = readControlMsg(t, s)
	videoCanceled := false
	m.mu.Lock()
	m.videoCancel = func() { videoCanceled = true }
	m.mu.Unlock()
	frames, leave, err := m.SubscribeFrames()
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	receiveFrame(t, frames)
	<-ended
	select {
	case _, ok := <-frames:
		if ok {
			t.Fatal("unexpected frame")
		}
	case <-time.After(time.Second):
		t.Fatal("viewer was not closed when capture ended")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if videoCanceled {
		t.Fatal("capture ending canceled the video stream")
	}
	if m.controller != s || len(m.sessions) == 0 {
		t.Fatal("capture ending closed the control session")
	}
	m.videoCancel = nil
}
