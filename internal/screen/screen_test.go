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
	var offer struct{ Supported bool }
	if err := json.Unmarshal(m.computer("self").Outputs["screen"], &offer); err != nil || !offer.Supported {
		t.Fatal("screen offer missing")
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
