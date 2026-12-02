package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeDesktop struct {
	releaseHook   func()
	mu            sync.Mutex
	inputs        []Input
	releases      int
	closes        int
	clipboard     string
	readCalls     int
	writeCalls    int
	applyErr      error
	releaseErr    error
	readErr       error
	writeErr      error
	applyHook     func(Input)
	appliedNotify chan Input
}

func newFakeDesktop() *fakeDesktop {
	return &fakeDesktop{
		appliedNotify: make(chan Input, 64),
	}
}

func (f *fakeDesktop) Apply(in Input) error {
	if f.applyHook != nil {
		f.applyHook(in)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.applyErr != nil {
		return f.applyErr
	}
	f.inputs = append(f.inputs, in)
	select {
	case f.appliedNotify <- in:
	default:
	}
	return nil
}

func (f *fakeDesktop) Release() error {
	if f.releaseHook != nil {
		f.releaseHook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases++
	return f.releaseErr
}

func TestHandoffWaitsForNativeRelease(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &allow}); err != nil {
		t.Fatal(err)
	}
	entered, unblock := make(chan struct{}), make(chan struct{})
	var once sync.Once
	d := newFakeDesktop()
	d.releaseHook = func() { once.Do(func() { close(entered); <-unblock }) }
	opened := make(chan struct{}, 2)
	m.SetNative(nil, func() (DesktopSession, error) { opened <- struct{}{}; return d, nil })
	s1, _ := m.OpenControl(ctx)
	s2, _ := m.OpenControl(ctx)
	defer s1.Close()
	defer s2.Close()
	_ = readControlMsg(t, s1)
	_ = readControlMsg(t, s2)
	_ = s1.HandleJSON([]byte(`{"type":"acquire"}`))
	_ = readControlMsg(t, s1)
	<-opened
	released := make(chan struct{})
	go func() { s1.handleRelease(); close(released) }()
	<-entered
	acquired := make(chan struct{})
	go func() { s2.handleAcquire(time.Now()); close(acquired) }()
	select {
	case <-opened:
		close(unblock)
		t.Fatal("new desktop opened before old native release completed")
	case <-time.After(30 * time.Millisecond):
	}
	close(unblock)
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("release blocked")
	}
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("acquire blocked")
	}
}

func TestReleaseEventsRespectQueueBound(t *testing.T) {
	l := newControllerLease(nil, nil, nil, time.Now(), time.Second, time.Second, 1, false)
	up := controlAction{kind: actionInput, input: Input{Type: "key", Code: "KeyA"}}
	if err := l.enqueue(up); err != nil {
		t.Fatal(err)
	}
	if err := l.enqueue(up); !errors.Is(err, ErrRateLimit) {
		t.Fatalf("unbounded release queue: %v", err)
	}
}

func TestControlRejectsMissingRequiredInputFields(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s)
	for _, raw := range []string{
		`{"type":"key","code":"KeyA"}`,
		`{"type":"key","code":"KeyA","down":null}`,
		`{"type":"pointer","kind":"down","x":0,"y":0,"width":1920,"height":1080}`,
		`{"type":"pointer","kind":"move","width":1920,"height":1080}`,
		`{"type":"wheel","x":0,"y":0,"width":1920,"height":1080}`,
	} {
		if err := s.HandleJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		if msg := readControlMsg(t, s); msg.Code != "invalid" {
			t.Fatalf("%s: %+v", raw, msg)
		}
	}
}

func (f *fakeDesktop) ReadClipboard() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCalls++
	if f.readErr != nil {
		return "", f.readErr
	}
	return f.clipboard, nil
}

func (f *fakeDesktop) WriteClipboard(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writeCalls++
	if f.writeErr != nil {
		return f.writeErr
	}
	f.clipboard = text
	return nil
}

func (f *fakeDesktop) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return nil
}

func (f *fakeDesktop) snapshotInputs() []Input {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Input, len(f.inputs))
	copy(out, f.inputs)
	return out
}

func (f *fakeDesktop) counts() (releases, closes, reads, writes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releases, f.closes, f.readCalls, f.writeCalls
}

func readControlMsg(t *testing.T, s *ControlSession) ControlServerMessage {
	t.Helper()
	select {
	case msg := <-s.Messages():
		return msg
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for control server message")
		return ControlServerMessage{}
	}
}

func TestControlExclusiveLeaseBusyAndOldCleanupIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	var desktops []*fakeDesktop
	var deskMu sync.Mutex
	m.SetNative(nil, func() (DesktopSession, error) {
		d := newFakeDesktop()
		deskMu.Lock()
		desktops = append(desktops, d)
		deskMu.Unlock()
		return d, nil
	})
	m.SetDesktopSize(1920, 1080)

	s1, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	if hello := readControlMsg(t, s1); hello.Type != "hello" || hello.ControlAllowed == nil || *hello.ControlAllowed {
		t.Fatalf("initial hello = %+v", hello)
	}

	// Acquire while allowScreenControl is false must fail.
	if err := s1.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s1); msg.Type != "error" || msg.Code != "control_disabled" {
		t.Fatalf("expected control_disabled error, got %+v", msg)
	}
	if msg := readControlMsg(t, s1); msg.Type != "control" || msg.State != "released" {
		t.Fatalf("expected released state, got %+v", msg)
	}

	// Enable screen control.
	tr := true
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &tr}); err != nil {
		t.Fatal(err)
	}
	if hello := readControlMsg(t, s1); hello.Type != "hello" || hello.ControlAllowed == nil || !*hello.ControlAllowed {
		t.Fatalf("updated hello = %+v", hello)
	}

	// First session acquires control.
	if err := s1.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s1); msg.Type != "control" || msg.State != "granted" {
		t.Fatalf("s1 acquire = %+v", msg)
	}

	// Second session receives busy and does not preempt s1.
	s2, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	_ = readControlMsg(t, s2) // hello
	if err := s2.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s2); msg.Type != "control" || msg.State != "busy" {
		t.Fatalf("s2 acquire = %+v", msg)
	}

	// s1 releases control (idempotent).
	if err := s1.HandleJSON([]byte(`{"type":"release"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s1); msg.Type != "control" || msg.State != "released" {
		t.Fatalf("s1 release = %+v", msg)
	}
	if err := s1.HandleJSON([]byte(`{"type":"release"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s1); msg.Type != "control" || msg.State != "released" {
		t.Fatalf("s1 second release = %+v", msg)
	}

	// s2 now acquires control.
	if err := s2.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s2); msg.Type != "control" || msg.State != "granted" {
		t.Fatalf("s2 second acquire = %+v", msg)
	}

	// Old session s1 calling release or Close must not release s2's desktop keys.
	if err := s1.HandleJSON([]byte(`{"type":"release"}`)); err != nil {
		t.Fatal(err)
	}
	_ = readControlMsg(t, s1)
	s1.Close()

	deskMu.Lock()
	if len(desktops) != 2 {
		deskMu.Unlock()
		t.Fatalf("expected 2 desktop instances, got %d", len(desktops))
	}
	d1, d2 := desktops[0], desktops[1]
	deskMu.Unlock()

	if rel1, cls1, _, _ := d1.counts(); rel1 != 1 || cls1 != 1 {
		t.Fatalf("d1 counts: releases=%d closes=%d", rel1, cls1)
	}
	if rel2, cls2, _, _ := d2.counts(); rel2 != 0 || cls2 != 0 {
		t.Fatalf("old session cleanup touched new controller desktop: releases=%d closes=%d", rel2, cls2)
	}
}

func TestControlHeartbeatTimeoutReleasesAndAllowsTakeover(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetHeartbeatTimeout(35 * time.Millisecond)
	d1 := newFakeDesktop()
	d2 := newFakeDesktop()
	calls := 0
	m.SetNative(nil, func() (DesktopSession, error) {
		calls++
		if calls == 1 {
			return d1, nil
		}
		return d2, nil
	})
	tr := true
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &tr}); err != nil {
		t.Fatal(err)
	}

	s1, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	_ = readControlMsg(t, s1) // hello
	if err := s1.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s1); msg.State != "granted" {
		t.Fatalf("expected granted, got %+v", msg)
	}

	// Wait for heartbeat timeout to expire.
	errMsg := readControlMsg(t, s1)
	relMsg := readControlMsg(t, s1)
	if errMsg.Type != "error" || errMsg.Code != "heartbeat_timeout" || relMsg.Type != "control" || relMsg.State != "released" {
		t.Fatalf("timeout messages = %+v, %+v", errMsg, relMsg)
	}
	if rel, cls, _, _ := d1.counts(); rel != 1 || cls != 1 {
		t.Fatalf("d1 not released on timeout: releases=%d closes=%d", rel, cls)
	}

	// Another session can now acquire control.
	s2, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	_ = readControlMsg(t, s2)
	if err := s2.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if msg := readControlMsg(t, s2); msg.State != "granted" {
		t.Fatalf("s2 acquire after timeout = %+v", msg)
	}
}

func TestControlRevocationDropsQueuedEventsAndReportsReleaseError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	firstEntered := make(chan struct{})
	blockFirst := make(chan struct{})
	d := newFakeDesktop()
	d.releaseErr = errors.New("simulated release error")
	var once sync.Once
	d.applyHook = func(in Input) {
		once.Do(func() {
			close(firstEntered)
			<-blockFirst
		})
	}
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
	tr := true
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &tr}); err != nil {
		t.Fatal(err)
	}

	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s)
	_ = s.HandleJSON([]byte(`{"type":"acquire"}`))
	_ = readControlMsg(t, s)

	// Queue first event (which blocks inside Apply) and second event (which sits in queue).
	_ = s.HandleJSON([]byte(`{"type":"key","code":"KeyA","down":true}`))
	<-firstEntered
	_ = s.HandleJSON([]byte(`{"type":"key","code":"KeyB","down":true}`))

	// Revoke control while KeyB is still queued.
	revokedDone := make(chan error, 1)
	fl := false
	go func() {
		revokedDone <- m.UpdateSettings(SettingsPatch{AllowScreenControl: &fl})
	}()
	// Unblock first Apply so revocation can complete.
	time.Sleep(10 * time.Millisecond)
	close(blockFirst)
	if err := <-revokedDone; err != nil {
		t.Fatal(err)
	}

	// Ensure KeyB was dropped and never executed after revocation.
	got := d.snapshotInputs()
	if len(got) != 1 || got[0].Code != "KeyA" {
		t.Fatalf("queued event executed after revocation: %+v", got)
	}

	// Verify release_failed error and released state were reported.
	msg1 := readControlMsg(t, s)
	msg2 := readControlMsg(t, s)
	if msg1.Type != "error" || msg1.Code != "release_failed" || msg2.Type != "control" || msg2.State != "released" {
		t.Fatalf("expected release_failed and released, got %+v and %+v", msg1, msg2)
	}
}

func TestControlInputValidationMoveCoalescingAndOrdering(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetDesktopSize(1920, 1080)

	firstEntered := make(chan struct{})
	blockFirst := make(chan struct{})
	d := newFakeDesktop()
	var once sync.Once
	d.applyHook = func(in Input) {
		once.Do(func() {
			close(firstEntered)
			<-blockFirst
		})
	}
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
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

	// Invalid messages must be rejected with error responses and not reach Apply.
	invalidPayloads := []string{
		`{"type":"unknown"}`,
		`{"type":"acquire","extra":1}`,
		`{"type":"pointer","kind":"move","x":1.5,"y":0.5,"width":1920,"height":1080}`,
		`{"type":"pointer","kind":"move","x":0.5,"y":0.5,"button":0,"width":1920,"height":1080}`,
		`{"type":"pointer","kind":"move","y":0.5,"width":1920,"height":1080}`,
		`{"type":"pointer","kind":"down","x":0.5,"y":0.5,"width":1920,"height":1080}`,
		`{"type":"wheel","dx":10,"x":0.5,"y":0.5,"width":1920,"height":1080}`,
		`{"type":"wheel","dx":10,"dy":10,"y":0.5,"width":1920,"height":1080}`,
		`{"type":"key","code":"NotAKey","down":true}`,
		`{"type":"key","code":"KeyA"}`,
		`{"type":"text","text":""}`,
		`{"type":"text","text":"bad\u0000text"}`,
	}
	for _, payload := range invalidPayloads {
		if err := s.HandleJSON([]byte(payload)); err != nil {
			t.Fatalf("payload %s returned fatal err: %v", payload, err)
		}
		if msg := readControlMsg(t, s); msg.Type != "error" {
			t.Fatalf("payload %s did not return error: %+v", payload, msg)
		}
	}

	// Send pointer down (blocks in Apply), followed by 3 consecutive moves, pointer up, key down, text, key up.
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"down","x":0.1,"y":0.1,"button":0,"width":1920,"height":1080}`))
	<-firstEntered
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.2,"y":0.2,"width":1920,"height":1080}`))
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.3,"y":0.3,"width":1920,"height":1080}`))
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.4,"y":0.4,"width":1920,"height":1080}`))
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"up","x":0.4,"y":0.4,"button":0,"width":1920,"height":1080}`))
	_ = s.HandleJSON([]byte(`{"type":"key","code":"ShiftLeft","down":true}`))
	_ = s.HandleJSON([]byte(`{"type":"text","text":"臺灣"}`))
	_ = s.HandleJSON([]byte(`{"type":"key","code":"ShiftLeft","down":false}`))
	close(blockFirst)

	for i := 0; i < 6; i++ {
		select {
		case <-d.appliedNotify:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for applied input %d", i)
		}
	}
	got := d.snapshotInputs()
	if len(got) != 6 {
		t.Fatalf("expected 6 inputs after move coalescing, got %d: %+v", len(got), got)
	}
	if got[0].Kind != "down" || got[1].Kind != "move" || got[1].X != 0.4 || got[2].Kind != "up" ||
		got[3].Code != "ShiftLeft" || !got[3].Down || got[4].Text != "臺灣" || got[5].Code != "ShiftLeft" || got[5].Down {
		t.Fatalf("unexpected input order: %+v", got)
	}
}

func TestControlDesktopResizeReleasesKeysAndRejectsStaleSize(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetDesktopSize(1920, 1080)
	d := newFakeDesktop()
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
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

	// Resize desktop to 2560x1440 -> must immediately release held inputs.
	m.SetDesktopSize(2560, 1440)
	if rel, _, _, _ := d.counts(); rel != 1 {
		t.Fatalf("expected release on desktop resize, got %d", rel)
	}

	// Pointer event with stale 1920x1080 dimensions must be rejected.
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.5,"y":0.5,"width":1920,"height":1080}`))
	if msg := readControlMsg(t, s); msg.Type != "error" || msg.Code != "stale_size" {
		t.Fatalf("expected stale_size error, got %+v", msg)
	}

	// Pointer event with matching 2560x1440 dimensions succeeds.
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.5,"y":0.5,"width":2560,"height":1440}`))
	select {
	case in := <-d.appliedNotify:
		if in.Width != 2560 || in.Height != 1440 {
			t.Fatalf("applied input = %+v", in)
		}
	case <-time.After(time.Second):
		t.Fatal("matching pointer input was not applied")
	}
}

func TestControlClipboardPermissionsBaselineAckEchoAndNoLogLeak(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetClipboardPollInterval(15 * time.Millisecond)
	d := newFakeDesktop()
	d.clipboard = "initial-baseline-secret"
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })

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

	// Host clipboard permission is still false -> clipboard-enable must be rejected.
	_ = s.HandleJSON([]byte(`{"type":"clipboard-enable","enabled":true}`))
	if msg := readControlMsg(t, s); msg.Type != "error" || msg.Code != "clipboard_disabled" {
		t.Fatalf("expected clipboard_disabled, got %+v", msg)
	}

	// Enable host clipboard permission.
	_ = m.UpdateSettings(SettingsPatch{AllowClipboard: &tr})
	if hello := readControlMsg(t, s); hello.Type != "hello" || hello.ClipboardAllowed == nil || !*hello.ClipboardAllowed {
		t.Fatalf("expected clipboardAllowed=true in hello, got %+v", hello)
	}

	// clipboard-get before session enables clipboard must still be rejected.
	_ = s.HandleJSON([]byte(`{"type":"clipboard-get"}`))
	if msg := readControlMsg(t, s); msg.Type != "error" || msg.Code != "clipboard_disabled" {
		t.Fatalf("expected clipboard_disabled before session enable, got %+v", msg)
	}

	// Session enables clipboard -> establishes baseline without sending initial clipboard overwrite.
	_ = s.HandleJSON([]byte(`{"type":"clipboard-enable","enabled":true}`))
	time.Sleep(40 * time.Millisecond)
	select {
	case unexpected := <-s.Messages():
		t.Fatalf("enabling clipboard must not overwrite client clipboard on baseline, got %+v", unexpected)
	default:
	}

	// clipboard-set writes to OS clipboard and sends ack ONLY after write succeeds, without echoing back.
	secretText := "機密剪貼簿內容\n第二行"
	_ = s.HandleJSON([]byte(`{"type":"clipboard-set","text":"` + strings.ReplaceAll(secretText, "\n", `\n`) + `","id":"cb-1"}`))
	if ack := readControlMsg(t, s); ack.Type != "ack" || ack.ID != "cb-1" {
		t.Fatalf("expected ack cb-1, got %+v", ack)
	}
	_, _, _, writesAfterFirst := d.counts()
	if writesAfterFirst != 1 {
		t.Fatalf("expected 1 write, got %d", writesAfterFirst)
	}

	// Wait across poll intervals to verify echo suppression (server does not echo clipboard-set back).
	time.Sleep(35 * time.Millisecond)
	select {
	case echoed := <-s.Messages():
		t.Fatalf("clipboard-set was echoed back by watcher: %+v", echoed)
	default:
	}

	// Sending identical clipboard-set again suppresses duplicate OS write while still acknowledging.
	_ = s.HandleJSON([]byte(`{"type":"clipboard-set","text":"` + strings.ReplaceAll(secretText, "\n", `\n`) + `","id":"cb-2"}`))
	if ack := readControlMsg(t, s); ack.Type != "ack" || ack.ID != "cb-2" {
		t.Fatalf("expected ack cb-2, got %+v", ack)
	}
	if _, _, _, writesAfterSecond := d.counts(); writesAfterSecond != 1 {
		t.Fatalf("duplicate clipboard-set wrote to OS again: %d", writesAfterSecond)
	}

	// If remote OS clipboard changed between poll ticks, clipboard-set with secretText must re-write before ack.
	d.mu.Lock()
	d.clipboard = "體外插隊剪貼簿"
	d.mu.Unlock()
	_ = s.HandleJSON([]byte(`{"type":"clipboard-set","text":"` + strings.ReplaceAll(secretText, "\n", `\n`) + `","id":"cb-2b"}`))
	if ack := readControlMsg(t, s); ack.Type != "ack" || ack.ID != "cb-2b" {
		t.Fatalf("expected ack cb-2b, got %+v", ack)
	}
	if _, _, _, writesAfterOverwrite := d.counts(); writesAfterOverwrite != 2 {
		t.Fatalf("expected OS write when remote clipboard drifted between polls, got %d", writesAfterOverwrite)
	}

	// Remote OS clipboard changes to new text and then empty string "" -> watcher pushes both with revisions.
	d.mu.Lock()
	d.clipboard = "遠端複製文字"
	d.mu.Unlock()
	if cb := readControlMsg(t, s); cb.Type != "clipboard" || cb.Text == nil || *cb.Text != "遠端複製文字" || cb.Revision != 1 {
		t.Fatalf("remote clipboard push = %+v", cb)
	}

	d.mu.Lock()
	d.clipboard = ""
	d.mu.Unlock()
	if cb := readControlMsg(t, s); cb.Type != "clipboard" || cb.Text == nil || *cb.Text != "" || cb.Revision != 2 {
		t.Fatalf("empty remote clipboard push = %+v", cb)
	}

	// Disabling host allowClipboard immediately stops reading/writing.
	fl := false
	_ = m.UpdateSettings(SettingsPatch{AllowClipboard: &fl})
	_ = readControlMsg(t, s) // updated hello
	_ = s.HandleJSON([]byte(`{"type":"clipboard-set","text":"blocked","id":"cb-3"}`))
	if msg := readControlMsg(t, s); msg.Type != "error" || msg.Code != "clipboard_disabled" {
		t.Fatalf("expected clipboard_disabled after host revoke, got %+v", msg)
	}

	// Verify watcher does not read or write after disable and after session close.
	_, _, readsAtDisable, writesAtDisable := d.counts()
	time.Sleep(35 * time.Millisecond)
	s.Close()
	time.Sleep(35 * time.Millisecond)
	_, _, readsAfterClose, writesAfterClose := d.counts()
	if readsAfterClose != readsAtDisable || writesAfterClose != writesAtDisable {
		t.Fatalf("clipboard accessed after disable/close: reads %d->%d, writes %d->%d",
			readsAtDisable, readsAfterClose, writesAtDisable, writesAfterClose)
	}

	if strings.Contains(logBuf.String(), "機密剪貼簿內容") || strings.Contains(logBuf.String(), "遠端複製文字") {
		t.Fatalf("clipboard content leaked to logs: %s", logBuf.String())
	}
}

func TestControlRateLimitDisconnectsAndReleases(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetLimits(8, 5)
	d := newFakeDesktop()
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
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

	var rateErr error
	for i := 0; i < 10; i++ {
		if err := s.HandleJSON([]byte(`{"type":"heartbeat"}`)); err != nil {
			rateErr = err
			break
		}
	}
	if !errors.Is(rateErr, ErrRateLimit) {
		t.Fatalf("expected ErrRateLimit, got %v", rateErr)
	}
	if rel, cls, _, _ := d.counts(); rel != 1 || cls != 1 {
		t.Fatalf("rate limit did not release desktop: releases=%d closes=%d", rel, cls)
	}
}

func TestControlDisplayMessageAndHelloDisplays(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	if err := m.UpdateSettings(SettingsPatch{AllowScreenControl: &allow}); err != nil {
		t.Fatal(err)
	}
	layout := []Display{{Index: 0, Name: "a", Width: 1920, Height: 1080, Primary: true}, {Index: 1, Name: "b", X: 1920, Width: 1280, Height: 720}}
	m.SetDisplays(func() []Display { return layout }, nil)
	d := newFakeDesktop()
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
	m.SetDisplaySize(0, 1920, 1080)
	m.SetDisplaySize(1, 1280, 720)

	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if hello := readControlMsg(t, s); hello.Type != "hello" || len(hello.Displays) != 2 || hello.Displays[1].X != 1920 {
		t.Fatalf("hello = %+v", hello)
	}
	_ = s.HandleJSON([]byte(`{"type":"acquire"}`))
	_ = readControlMsg(t, s)

	for _, raw := range []string{`{"type":"display","index":2}`, `{"type":"display"}`, `{"type":"display","index":-1}`, `{"type":"display","index":0,"x":1}`} {
		_ = s.HandleJSON([]byte(raw))
		if msg := readControlMsg(t, s); msg.Type != "error" {
			t.Fatalf("%s: %+v", raw, msg)
		}
	}

	_ = s.HandleJSON([]byte(`{"type":"display","index":1}`))
	// Pointer events are validated against display 1, so the primary's size is stale now.
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.5,"y":0.5,"width":1920,"height":1080}`))
	if msg := readControlMsg(t, s); msg.Code != "stale_size" {
		t.Fatalf("primary-sized pointer on display 1: %+v", msg)
	}
	_ = s.HandleJSON([]byte(`{"type":"pointer","kind":"move","x":0.5,"y":0.5,"width":1280,"height":720}`))
	select {
	case in := <-d.appliedNotify:
		if in.Display != 1 || in.Width != 1280 {
			t.Fatalf("applied %+v", in)
		}
	case <-time.After(time.Second):
		t.Fatal("pointer on selected display was not applied")
	}
}

func TestSubscribeDisplayFramesRejectsUnknownDisplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetDisplays(func() []Display {
		return []Display{{Index: 0, Width: 800, Height: 600, Primary: true}, {Index: 1, Width: 640, Height: 480}}
	}, func(ctx context.Context, display int) <-chan Frame {
		ch := make(chan Frame, 1)
		ch <- Frame{JPEG: []byte{byte(display)}, Width: 640, Height: 480}
		go func() { <-ctx.Done(); close(ch) }()
		return ch
	})
	if _, _, err := m.SubscribeDisplayFrames(5); !errors.Is(err, ErrUnknownDisplay) {
		t.Fatalf("err = %v, want ErrUnknownDisplay", err)
	}
	frames, leave, err := m.SubscribeDisplayFrames(1)
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	select {
	case f := <-frames:
		if len(f.JPEG) != 1 || f.JPEG[0] != 1 {
			t.Fatalf("frame from wrong display: %+v", f)
		}
	case <-time.After(time.Second):
		t.Fatal("no frame from display 1")
	}
	if w, h := m.displaySize(1); w != 640 || h != 480 {
		t.Fatalf("display 1 size %dx%d", w, h)
	}
}

func TestUnpluggedSecondaryMonitorResendsHello(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	unplug := make(chan struct{})
	m.SetDisplays(func() []Display {
		return []Display{{Index: 0, Width: 800, Height: 600, Primary: true}, {Index: 1, Width: 640, Height: 480}}
	}, func(ctx context.Context, display int) <-chan Frame {
		ch := make(chan Frame, 1)
		ch <- Frame{JPEG: []byte{1}, Width: 640, Height: 480}
		go func() {
			select {
			case <-ctx.Done():
			case <-unplug:
			}
			close(ch)
		}()
		return ch
	})
	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s) // initial hello
	frames, leave, err := m.SubscribeDisplayFrames(1)
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	<-frames
	close(unplug)
	// Without a new hello the client keeps reconnecting to the missing monitor.
	if msg := readControlMsg(t, s); msg.Type != "hello" {
		t.Fatalf("after unplug got %+v, want hello", msg)
	}
}

func TestControlClipboardDisableWinsRaceWithEnable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.SetClipboardPollInterval(5 * time.Millisecond)
	d := newFakeDesktop()
	d.clipboard = "baseline"
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
	tr, fl := true, false
	_ = m.UpdateSettings(SettingsPatch{AllowScreenControl: &tr, AllowClipboard: &tr})
	s, err := m.OpenControl(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = readControlMsg(t, s)
	_ = s.HandleJSON([]byte(`{"type":"acquire"}`))
	_ = readControlMsg(t, s)
	clips := make(chan string, 64)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-s.Messages():
				if !ok {
					return
				}
				if msg.Type == "clipboard" && msg.Text != nil {
					clips <- *msg.Text
				}
			}
		}
	}()
	lease := func() *controllerLease {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.controller.lease
	}()
	for i := 0; i < 20; i++ {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.HandleJSON([]byte(`{"type":"clipboard-enable","enabled":true}`))
		}()
		_ = m.UpdateSettings(SettingsPatch{AllowClipboard: &fl})
		<-done
		if lease.clipboardAllowed.Load() || lease.clipboardEnabled.Load() {
			t.Fatalf("iteration %d: clipboard re-enabled after the host disabled it", i)
		}
		_ = m.UpdateSettings(SettingsPatch{AllowClipboard: &tr})
	}
	_ = m.UpdateSettings(SettingsPatch{AllowClipboard: &fl})
	d.mu.Lock()
	d.clipboard = "leaked-secret"
	d.mu.Unlock()
	select {
	case text := <-clips:
		t.Fatalf("clipboard leaked after disable: %q", text)
	case <-time.After(50 * time.Millisecond):
	}

	// Re-enabling the host permission must let the session enable clipboard again.
	_ = m.UpdateSettings(SettingsPatch{AllowClipboard: &tr})
	if !lease.clipboardAllowed.Load() {
		t.Fatal("lease did not follow the re-enabled host permission")
	}
	_ = s.HandleJSON([]byte(`{"type":"clipboard-enable","enabled":true}`))
	time.Sleep(30 * time.Millisecond)
	d.mu.Lock()
	d.clipboard = "shared-again"
	d.mu.Unlock()
	select {
	case text := <-clips:
		if text != "shared-again" {
			t.Fatalf("clipboard push = %q", text)
		}
	case <-time.After(time.Second):
		t.Fatal("clipboard was not shared after re-enable")
	}
}

func TestControlBlockedInputKeepsLeaseAndThrottlesNotice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := New(ctx, t.TempDir(), true, Capture)
	if err != nil {
		t.Fatal(err)
	}
	d := newFakeDesktop()
	m.SetNative(nil, func() (DesktopSession, error) { return d, nil })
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

	// An elevated foreground window (e.g. Task Manager) makes SendInput fail under UIPI.
	d.mu.Lock()
	d.applyErr = fmt.Errorf("%w: SendInput injected 0/1 events", ErrInputBlocked)
	d.mu.Unlock()
	_ = s.HandleJSON([]byte(`{"type":"key","code":"KeyA","down":true}`))
	if msg := readControlMsg(t, s); msg.Type != "error" || msg.Code != "input_blocked" {
		t.Fatalf("expected input_blocked, got %+v", msg)
	}
	_ = s.HandleJSON([]byte(`{"type":"key","code":"KeyA","down":false}`))
	select {
	case msg := <-s.Messages():
		t.Fatalf("repeated blocked input must not flood notices, got %+v", msg)
	case <-time.After(50 * time.Millisecond):
	}

	// Once the elevated window is gone, input flows again on the same lease.
	d.mu.Lock()
	d.applyErr = nil
	d.mu.Unlock()
	_ = s.HandleJSON([]byte(`{"type":"key","code":"KeyB","down":true}`))
	select {
	case in := <-d.appliedNotify:
		if in.Code != "KeyB" {
			t.Fatalf("unexpected input %+v", in)
		}
	case <-time.After(time.Second):
		t.Fatal("lease was dropped after blocked input")
	}
}
