package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	MaxControlJSONBytes   = 256 << 10
	MaxClipboardTextBytes = 64 << 10
	MaxInputTextBytes     = 8 << 10
	MaxClipboardIDBytes   = 128

	DefaultHeartbeatTimeout      = 5 * time.Second
	DefaultClipboardPollInterval = 200 * time.Millisecond
	DefaultMaxPendingEvents      = 256
	DefaultMaxEventsPerSecond    = 1000

	// inputBlockedNoticeInterval spaces repeated input_blocked notices while an elevated window keeps focus.
	inputBlockedNoticeInterval = 3 * time.Second
)

var (
	ErrControlProtocol = errors.New("invalid control message")
	ErrRateLimit       = errors.New("input event rate limit exceeded")
)

// DesktopSession abstracts native input and clipboard operations for a single controller lease.
type DesktopSession interface {
	Apply(Input) error
	Release() error
	ReadClipboard() (string, error)
	WriteClipboard(string) error
	Close() error
}

// DesktopFactory opens a native or fake desktop session when control is granted.
type DesktopFactory func() (DesktopSession, error)

// ControlServerMessage is the wire representation of server-to-client messages on /screen/control/ws.
type ControlServerMessage struct {
	Type             string  `json:"type"`
	Version          *int    `json:"version,omitempty"`
	ControlAllowed   *bool   `json:"controlAllowed,omitempty"`
	ClipboardAllowed *bool   `json:"clipboardAllowed,omitempty"`
	State            string  `json:"state,omitempty"`
	Text             *string `json:"text,omitempty"`
	Revision         int64   `json:"revision,omitempty"`
	ID               string  `json:"id,omitempty"`
	Code             string  `json:"code,omitempty"`
	Message          string  `json:"message,omitempty"`
	// Cursor carries "cursor" and "cursor-shape" payloads; MarshalJSON flattens it (their "id" is an integer).
	Cursor *CursorMessage `json:"-"`
	// Displays is sent with hello so clients can offer a monitor selector.
	Displays []Display `json:"displays,omitempty"`
}

func intPtr(v int) *int          { return &v }
func boolPtr(v bool) *bool       { return &v }
func stringPtr(v string) *string { return &v }

func (m *Manager) now() time.Time {
	m.mu.Lock()
	fn := m.nowFunc
	m.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

// SetHeartbeatTimeout configures the controller lease heartbeat timeout (default 5s).
func (m *Manager) SetHeartbeatTimeout(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	m.heartbeatTimeout = d
	m.mu.Unlock()
}

// SetClipboardPollInterval configures how often an enabled remote clipboard is checked.
func (m *Manager) SetClipboardPollInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	m.clipboardPoll = d
	m.mu.Unlock()
}

// SetLimits configures maximum pending queued events and maximum messages per second per control session.
func (m *Manager) SetLimits(maxPending, maxEventsPerSec int) {
	m.mu.Lock()
	if maxPending > 0 {
		m.maxPendingEvents = maxPending
	}
	if maxEventsPerSec > 0 {
		m.maxEventsPerSec = maxEventsPerSec
	}
	m.mu.Unlock()
}

// SetDesktopSize records the current physical primary-monitor dimensions used to validate pointer/wheel events.
func (m *Manager) SetDesktopSize(width, height int) { m.SetDisplaySize(0, width, height) }

// SetDisplaySize records the physical size of one monitor used to validate pointer/wheel events aimed at it.
func (m *Manager) SetDisplaySize(display, width, height int) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	m.mu.Lock()
	prev := m.sizes[display]
	changed := prev.width > 0 && prev.height > 0 && (prev.width != width || prev.height != height)
	m.sizes[display] = displaySize{width, height}
	var releaseLease *controllerLease
	if changed && m.controller != nil && m.controller.display == display {
		releaseLease = m.controller.lease
	}
	m.mu.Unlock()
	if releaseLease != nil {
		_ = releaseLease.releaseHeldInputs()
	}
}

func (m *Manager) currentSize() (int, int) { return m.displaySize(0) }

func (m *Manager) displaySize(display int) (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sizes[display].width, m.sizes[display].height
}

// OpenControl opens a new control WebSocket session and queues the initial hello message.
func (m *Manager) OpenControl(ctx context.Context) (*ControlSession, error) {
	return m.openControl(ctx, true)
}

// openControl opens a session; wantsCursor sessions receive cursor shape and position messages.
func (m *Manager) openControl(ctx context.Context, wantsCursor bool) (*ControlSession, error) {
	m.mu.Lock()
	if !m.allowed || !m.supported || m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, ErrUnavailable
	}
	s := &ControlSession{
		m:               m,
		out:             make(chan ControlServerMessage, 256),
		closed:          make(chan struct{}),
		maxEventsPerSec: m.maxEventsPerSec,
		windowStart:     m.nowFunc(),
		wantsCursor:     wantsCursor,
	}
	m.sessions[s] = struct{}{}
	s.sendHello(m.controlAllowedLocked(), m.clipboardAllowedLocked(), m.displaysLocked())
	m.syncCursorPollerLocked()
	m.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			s.Close()
		case <-s.closed:
		}
	}()
	return s, nil
}

func (m *Manager) broadcastHelloLocked() {
	controlAllowed := m.controlAllowedLocked()
	clipboardAllowed := m.clipboardAllowedLocked()
	displays := m.displaysLocked()
	for s := range m.sessions {
		s.sendHello(controlAllowed, clipboardAllowed, displays)
	}
}

func (m *Manager) disableClipboardLocked() {
	if m.controller != nil && m.controller.lease != nil {
		m.controller.lease.clipboardAllowed.Store(false)
		m.controller.lease.setClipboardEnabled(false)
	}
}

func (m *Manager) revokeControllerLocked(notifyReleased bool) {
	if m.controller == nil {
		return
	}
	s := m.controller
	lease := s.lease
	m.controller = nil
	s.lease = nil
	if lease != nil {
		if err := lease.revoke(); err != nil {
			s.sendError("release_failed", err.Error())
		}
	}
	if notifyReleased {
		s.sendControl("released")
	}
}

func (m *Manager) expireLease(s *ControlSession, lease *controllerLease) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	m.mu.Lock()
	if m.controller != s || s.lease != lease {
		m.mu.Unlock()
		_ = lease.revoke()
		return
	}
	m.controller = nil
	s.lease = nil
	m.mu.Unlock()

	if err := lease.revoke(); err != nil {
		s.sendError("release_failed", err.Error())
	}
	s.sendError("heartbeat_timeout", "Control lease expired due to missing heartbeat.")
	s.sendControl("released")
}

func (m *Manager) revokeSessionLeaseWithError(s *ControlSession, lease *controllerLease, code, message string) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	m.mu.Lock()
	if m.controller == s && s.lease == lease {
		m.controller = nil
		s.lease = nil
	}
	m.mu.Unlock()

	if err := lease.revoke(); err != nil {
		s.sendError("release_failed", err.Error())
	}
	if code != "" {
		s.sendError(code, message)
	}
	s.sendControl("released")
}

// ControlSession represents one connected /screen/control/ws client.
type ControlSession struct {
	m      *Manager
	out    chan ControlServerMessage
	closed chan struct{}
	once   sync.Once

	lease *controllerLease
	// display is the monitor this session's pointer input is relative to; guarded by Manager.mu.
	display int

	wantsCursor bool
	cursor      sessionCursor // guarded by Manager.mu

	rateMu          sync.Mutex
	windowStart     time.Time
	eventsInWindow  int
	maxEventsPerSec int
}

// Messages returns the outgoing server-to-client message stream.
func (s *ControlSession) Messages() <-chan ControlServerMessage {
	return s.out
}

// Done is closed when the control session is terminated by the client or server.
func (s *ControlSession) Done() <-chan struct{} {
	return s.closed
}

// Close releases any held control lease (without affecting any newer controller) and closes the session.
func (s *ControlSession) Close() {
	s.m.controlMu.Lock()
	defer s.m.controlMu.Unlock()
	s.m.mu.Lock()
	delete(s.m.sessions, s)
	s.m.syncCursorPollerLocked()
	var lease *controllerLease
	if s.m.controller == s {
		lease = s.lease
		s.m.controller = nil
		s.lease = nil
	} else if s.lease != nil {
		lease = s.lease
		s.lease = nil
	}
	s.m.mu.Unlock()

	if lease != nil {
		_ = lease.revoke()
	}
	s.closeFromManagerLocked()
}

func (s *ControlSession) closeFromManagerLocked() {
	s.once.Do(func() {
		close(s.closed)
	})
}

func (s *ControlSession) send(msg ControlServerMessage) {
	select {
	case <-s.closed:
		return
	default:
	}
	select {
	case s.out <- msg:
	case <-s.closed:
	default:
		// Outbound buffer exhausted by an unresponsive client; terminate session.
		go s.Close()
	}
}

func (s *ControlSession) sendHello(controlAllowed, clipboardAllowed bool, displays []Display) {
	s.send(ControlServerMessage{
		Type:             "hello",
		Version:          intPtr(ProtocolVersion),
		ControlAllowed:   boolPtr(controlAllowed),
		ClipboardAllowed: boolPtr(clipboardAllowed),
		Displays:         displays,
	})
}

func (s *ControlSession) sendControl(state string) {
	s.send(ControlServerMessage{
		Type:  "control",
		State: state,
	})
}

func (s *ControlSession) sendClipboard(text string, revision int64) {
	s.send(ControlServerMessage{
		Type:     "clipboard",
		Text:     stringPtr(text),
		Revision: revision,
	})
}

func (s *ControlSession) sendAck(id string) {
	s.send(ControlServerMessage{
		Type: "ack",
		ID:   id,
	})
}

func (s *ControlSession) sendError(code, message string) {
	s.send(ControlServerMessage{
		Type:    "error",
		Code:    code,
		Message: message,
	})
}

func (s *ControlSession) checkRateLimit(now time.Time) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if s.maxEventsPerSec <= 0 {
		return true
	}
	if now.Sub(s.windowStart) >= time.Second {
		s.windowStart = now
		s.eventsInWindow = 0
	}
	s.eventsInWindow++
	return s.eventsInWindow <= s.maxEventsPerSec
}

// HandleJSON validates and processes a single client text message on /screen/control/ws.
// Returning a non-nil error indicates the connection must be closed and any held lease released.
func (s *ControlSession) HandleJSON(raw []byte) error {
	select {
	case <-s.closed:
		return ErrUnavailable
	default:
	}
	if len(raw) == 0 || len(raw) > MaxControlJSONBytes || !utf8.Valid(raw) {
		s.sendError("invalid", "Control message exceeds size limit or is not valid UTF-8.")
		s.Close()
		return ErrControlProtocol
	}
	now := s.m.now()
	if !s.checkRateLimit(now) {
		s.sendError("rate_limit", "Input event rate limit exceeded.")
		s.Close()
		return ErrRateLimit
	}

	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Type == "" {
		s.sendError("invalid", "Control message is not valid JSON.")
		return nil
	}

	switch env.Type {
	case "acquire":
		var msg struct {
			Type string `json:"type"`
		}
		if !decodeStrictJSON(raw, &msg) {
			s.sendError("invalid", "Acquire message has invalid fields.")
			return nil
		}
		s.handleAcquire(now)
		return nil

	case "release":
		var msg struct {
			Type string `json:"type"`
		}
		if !decodeStrictJSON(raw, &msg) {
			s.sendError("invalid", "Release message has invalid fields.")
			return nil
		}
		s.handleRelease()
		return nil

	case "heartbeat":
		var msg struct {
			Type string `json:"type"`
		}
		if !decodeStrictJSON(raw, &msg) {
			s.sendError("invalid", "Heartbeat message has invalid fields.")
			return nil
		}
		s.handleHeartbeat(now)
		return nil

	case "display":
		var msg struct {
			Type  string `json:"type"`
			Index *int   `json:"index"`
		}
		if !decodeStrictJSON(raw, &msg) || msg.Index == nil || *msg.Index < 0 {
			s.sendError("invalid", "Display message requires a non-negative index.")
			return nil
		}
		s.handleDisplay(*msg.Index)
		return nil

	case "pointer":
		var msg struct {
			Type   string   `json:"type"`
			Kind   string   `json:"kind"`
			X      *float64 `json:"x"`
			Y      *float64 `json:"y"`
			Button *int     `json:"button"`
			Width  int      `json:"width"`
			Height int      `json:"height"`
		}
		if !decodeStrictJSON(raw, &msg) || msg.X == nil || msg.Y == nil {
			s.sendError("invalid", "Pointer message has invalid fields.")
			return nil
		}
		if msg.Kind == "move" && msg.Button != nil {
			s.sendError("invalid", "Pointer move must not include a button.")
			return nil
		}
		if (msg.Kind == "down" || msg.Kind == "up") && msg.Button == nil {
			s.sendError("invalid", "Pointer down/up requires a button.")
			return nil
		}
		if (msg.Kind == "down" || msg.Kind == "up") && msg.Button == nil {
			s.sendError("invalid", "Pointer down/up requires a button.")
			return nil
		}
		var button int
		if msg.Button != nil {
			button = *msg.Button
		}
		in := Input{
			Type:   "pointer",
			Kind:   msg.Kind,
			X:      *msg.X,
			Y:      *msg.Y,
			Button: button,
			Width:  msg.Width,
			Height: msg.Height,
		}
		return s.handleInput(in)

	case "wheel":
		var msg struct {
			Type   string   `json:"type"`
			DX     *float64 `json:"dx"`
			DY     *float64 `json:"dy"`
			X      *float64 `json:"x"`
			Y      *float64 `json:"y"`
			Width  int      `json:"width"`
			Height int      `json:"height"`
		}
		if !decodeStrictJSON(raw, &msg) || msg.DX == nil || msg.DY == nil || msg.X == nil || msg.Y == nil {
			s.sendError("invalid", "Wheel message has invalid fields.")
			return nil
		}
		in := Input{
			Type:   "wheel",
			DX:     *msg.DX,
			DY:     *msg.DY,
			X:      *msg.X,
			Y:      *msg.Y,
			Width:  msg.Width,
			Height: msg.Height,
		}
		return s.handleInput(in)

	case "key":
		var msg struct {
			Type string `json:"type"`
			Code string `json:"code"`
			Down *bool  `json:"down"`
		}
		if !decodeStrictJSON(raw, &msg) || msg.Down == nil {
			s.sendError("invalid", "Key message has invalid fields.")
			return nil
		}
		in := Input{
			Type: "key",
			Code: msg.Code,
			Down: *msg.Down,
		}
		return s.handleInput(in)

	case "text":
		var msg struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if !decodeStrictJSON(raw, &msg) {
			s.sendError("invalid", "Text message has invalid fields.")
			return nil
		}
		in := Input{
			Type: "text",
			Text: msg.Text,
		}
		return s.handleInput(in)

	case "clipboard-enable":
		var msg struct {
			Type    string `json:"type"`
			Enabled *bool  `json:"enabled"`
		}
		if !decodeStrictJSON(raw, &msg) || msg.Enabled == nil {
			s.sendError("invalid", "Clipboard-enable requires a boolean enabled field.")
			return nil
		}
		s.handleClipboardEnable(*msg.Enabled)
		return nil

	case "clipboard-get":
		var msg struct {
			Type string `json:"type"`
		}
		if !decodeStrictJSON(raw, &msg) {
			s.sendError("invalid", "Clipboard-get has invalid fields.")
			return nil
		}
		return s.handleClipboardGet()

	case "clipboard-set":
		var msg struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
			ID   string  `json:"id"`
		}
		if !decodeStrictJSON(raw, &msg) || msg.Text == nil {
			s.sendError("invalid", "Clipboard-set requires text and id fields.")
			return nil
		}
		return s.handleClipboardSet(*msg.Text, msg.ID)

	default:
		s.sendError("unknown_type", "Unsupported control message type.")
		return nil
	}
}

func decodeStrictJSON(raw []byte, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	return true
}

func (s *ControlSession) handleAcquire(now time.Time) {
	s.m.controlMu.Lock()
	defer s.m.controlMu.Unlock()
	s.m.mu.Lock()
	if !s.m.controlAllowedLocked() {
		s.m.mu.Unlock()
		s.sendError("control_disabled", "Screen control is disabled on this computer.")
		s.sendControl("released")
		return
	}
	if s.m.controller != nil && s.m.controller != s {
		other := s.m.controller
		if other.lease != nil && !other.lease.isExpired(now) {
			s.m.mu.Unlock()
			s.sendControl("busy")
			return
		}
		// Existing controller lease timed out; revoke it before granting the new lease.
		expiredLease := other.lease
		s.m.controller = nil
		other.lease = nil
		if expiredLease != nil {
			if err := expiredLease.revoke(); err != nil {
				other.sendError("release_failed", err.Error())
			}
		}
		other.sendError("heartbeat_timeout", "Control lease expired due to missing heartbeat.")
		other.sendControl("released")
	}
	if s.m.controller == s && s.lease != nil && !s.lease.isRevoked() {
		s.lease.touchHeartbeat(now)
		s.m.mu.Unlock()
		s.sendControl("granted")
		return
	}
	openDesktop := s.m.openDesktop
	if openDesktop == nil {
		s.m.mu.Unlock()
		s.sendError("unavailable", "Native desktop control is not available.")
		return
	}
	desktop, err := openDesktop()
	if err != nil {
		s.m.mu.Unlock()
		s.sendError("unavailable", err.Error())
		return
	}
	lease := newControllerLease(
		s.m,
		s,
		desktop,
		now,
		s.m.heartbeatTimeout,
		s.m.clipboardPoll,
		s.m.maxPendingEvents,
		s.m.clipboardAllowedLocked(),
	)
	s.lease = lease
	s.m.controller = s
	s.m.mu.Unlock()

	lease.start()
	s.sendControl("granted")
}

func (s *ControlSession) handleRelease() {
	s.m.controlMu.Lock()
	defer s.m.controlMu.Unlock()
	s.m.mu.Lock()
	var lease *controllerLease
	if s.m.controller == s {
		lease = s.lease
		s.m.controller = nil
		s.lease = nil
	} else if s.lease != nil {
		lease = s.lease
		s.lease = nil
	}
	s.m.mu.Unlock()

	if lease != nil {
		if err := lease.revoke(); err != nil {
			s.sendError("release_failed", err.Error())
		}
	}
	s.sendControl("released")
}

// handleDisplay retargets this session's pointer input at another monitor, releasing anything held on the old one.
func (s *ControlSession) handleDisplay(index int) {
	if !s.m.ValidDisplay(index) {
		s.sendError("invalid_display", "Unknown display.")
		return
	}
	s.m.controlMu.Lock()
	defer s.m.controlMu.Unlock()
	s.m.mu.Lock()
	if s.display == index {
		s.m.mu.Unlock()
		return
	}
	var lease *controllerLease
	if s.m.controller == s {
		lease = s.lease
	}
	s.m.mu.Unlock()
	if lease != nil {
		_ = lease.releaseHeldInputs()
	}
	s.m.mu.Lock()
	s.display = index
	s.m.mu.Unlock()
}

func (s *ControlSession) currentDisplay() int {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.display
}

func (s *ControlSession) handleHeartbeat(now time.Time) {
	s.m.mu.Lock()
	var lease *controllerLease
	if s.m.controller == s {
		lease = s.lease
	}
	s.m.mu.Unlock()
	if lease != nil {
		lease.touchHeartbeat(now)
	}
}

func (s *ControlSession) activeLease() (*controllerLease, bool, bool) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.m.controller != s || s.lease == nil || !s.m.controlAllowedLocked() {
		return nil, false, false
	}
	return s.lease, true, s.m.clipboardAllowedLocked()
}

func (s *ControlSession) handleInput(in Input) error {
	if err := ValidateInput(in); err != nil {
		s.sendError("invalid_input", err.Error())
		return nil
	}
	lease, ok, _ := s.activeLease()
	if !ok || lease.isRevoked() {
		s.sendError("not_controller", "Acquire control before sending input events.")
		return nil
	}
	if in.Type == "pointer" || in.Type == "wheel" {
		in.Display = s.currentDisplay()
		w, h := s.m.displaySize(in.Display)
		if w > 0 && h > 0 && (in.Width != w || in.Height != h) {
			_ = lease.releaseHeldInputs()
			s.sendError("stale_size", "Desktop dimensions changed; waiting for updated frame.")
			return nil
		}
	}
	if err := lease.enqueue(controlAction{kind: actionInput, input: in}); err != nil {
		if errors.Is(err, ErrRateLimit) {
			s.sendError("rate_limit", "Pending input queue limit exceeded.")
			s.Close()
			return err
		}
		s.sendError("not_controller", "Control session is no longer active.")
	}
	return nil
}

func (s *ControlSession) handleClipboardEnable(enabled bool) {
	// Check and update under m.mu so a concurrent settings change cannot re-enable a revoked clipboard.
	s.m.mu.Lock()
	if s.m.controller != s || s.lease == nil || !s.m.controlAllowedLocked() || s.lease.isRevoked() {
		s.m.mu.Unlock()
		s.sendError("not_controller", "Acquire control before configuring clipboard.")
		return
	}
	lease := s.lease
	if !enabled {
		lease.setClipboardEnabled(false)
		s.m.mu.Unlock()
		return
	}
	if !s.m.clipboardAllowedLocked() {
		s.m.mu.Unlock()
		s.sendError("clipboard_disabled", "Clipboard sharing is disabled on this computer.")
		return
	}
	lease.clipboardAllowed.Store(true)
	lease.setClipboardEnabled(true)
	s.m.mu.Unlock()
	_ = lease.enqueue(controlAction{kind: actionClipboardBaseline})
}

func (s *ControlSession) handleClipboardGet() error {
	lease, ok, clipboardAllowed := s.activeLease()
	if !ok || lease.isRevoked() {
		s.sendError("not_controller", "Acquire control before reading clipboard.")
		return nil
	}
	if !clipboardAllowed || !lease.clipboardEnabled.Load() {
		s.sendError("clipboard_disabled", "Clipboard sharing is not enabled.")
		return nil
	}
	if err := lease.enqueue(controlAction{kind: actionClipboardGet}); err != nil {
		if errors.Is(err, ErrRateLimit) {
			s.sendError("rate_limit", "Pending input queue limit exceeded.")
			s.Close()
			return err
		}
	}
	return nil
}

func (s *ControlSession) handleClipboardSet(text, id string) error {
	if id == "" || len(id) > MaxClipboardIDBytes || !utf8.ValidString(id) || strings.IndexByte(id, 0) >= 0 {
		s.sendError("invalid_clipboard", "Clipboard update id is invalid.")
		return nil
	}
	if err := validateClipboardText(text); err != nil {
		s.sendError("invalid_clipboard", err.Error())
		return nil
	}
	lease, ok, clipboardAllowed := s.activeLease()
	if !ok || lease.isRevoked() {
		s.sendError("not_controller", "Acquire control before writing clipboard.")
		return nil
	}
	if !clipboardAllowed || !lease.clipboardEnabled.Load() {
		s.sendError("clipboard_disabled", "Clipboard sharing is not enabled.")
		return nil
	}
	if err := lease.enqueue(controlAction{kind: actionClipboardSet, text: text, id: id}); err != nil {
		if errors.Is(err, ErrRateLimit) {
			s.sendError("rate_limit", "Pending input queue limit exceeded.")
			s.Close()
			return err
		}
	}
	return nil
}

type actionKind int

const (
	actionInput actionKind = iota
	actionClipboardBaseline
	actionClipboardGet
	actionClipboardSet
	// actionFlush closes done once every action queued before it has run.
	actionFlush
)

type controlAction struct {
	kind  actionKind
	input Input
	text  string
	id    string
	done  chan struct{}
}

type controllerLease struct {
	m       *Manager
	session *ControlSession
	desktop DesktopSession

	queueMu          sync.Mutex
	queue            []controlAction
	stopping         bool
	lastHeartbeat    time.Time
	heartbeatTimeout time.Duration
	clipboardPoll    time.Duration
	maxPending       int

	wakeCh   chan struct{}
	stopCh   chan struct{}
	stopOnce sync.Once

	execMu           sync.Mutex
	revoked          bool
	clipboardAllowed atomic.Bool
	clipboardEnabled atomic.Bool
	lastClipboard    string
	hasBaseline      bool
	revision         int64
	// lastBlockedNotice throttles input_blocked notices; only the action loop touches it.
	lastBlockedNotice time.Time
}

func newControllerLease(
	m *Manager,
	session *ControlSession,
	desktop DesktopSession,
	now time.Time,
	heartbeatTimeout time.Duration,
	clipboardPoll time.Duration,
	maxPending int,
	clipboardAllowed bool,
) *controllerLease {
	l := &controllerLease{
		m:                m,
		session:          session,
		desktop:          desktop,
		lastHeartbeat:    now,
		heartbeatTimeout: heartbeatTimeout,
		clipboardPoll:    clipboardPoll,
		maxPending:       maxPending,
		wakeCh:           make(chan struct{}, 1),
		stopCh:           make(chan struct{}),
	}
	l.clipboardAllowed.Store(clipboardAllowed)
	return l
}

func (l *controllerLease) start() {
	go l.run()
}

func (l *controllerLease) signalWake() {
	select {
	case l.wakeCh <- struct{}{}:
	default:
	}
}

func (l *controllerLease) touchHeartbeat(now time.Time) {
	l.queueMu.Lock()
	l.lastHeartbeat = now
	l.queueMu.Unlock()
}

func (l *controllerLease) isExpired(now time.Time) bool {
	l.queueMu.Lock()
	defer l.queueMu.Unlock()
	if l.stopping {
		return true
	}
	return now.Sub(l.lastHeartbeat) > l.heartbeatTimeout
}

func (l *controllerLease) isRevoked() bool {
	l.queueMu.Lock()
	defer l.queueMu.Unlock()
	return l.stopping
}

func (l *controllerLease) setClipboardEnabled(enabled bool) {
	l.clipboardEnabled.Store(enabled)
	if !enabled {
		l.execMu.Lock()
		l.hasBaseline = false
		l.lastClipboard = ""
		l.execMu.Unlock()
	}
}

func (l *controllerLease) releaseHeldInputs() error {
	l.execMu.Lock()
	defer l.execMu.Unlock()
	if l.revoked {
		return nil
	}
	return l.desktop.Release()
}

func (l *controllerLease) revoke() error {
	l.queueMu.Lock()
	l.stopping = true
	l.queue = nil
	l.queueMu.Unlock()

	l.stopOnce.Do(func() {
		close(l.stopCh)
	})
	l.clipboardEnabled.Store(false)

	l.execMu.Lock()
	defer l.execMu.Unlock()
	if l.revoked {
		return nil
	}
	l.revoked = true
	releaseErr := l.desktop.Release()
	closeErr := l.desktop.Close()
	if releaseErr != nil {
		return releaseErr
	}
	if closeErr != nil && !errors.Is(closeErr, ErrDesktopClosed) {
		return closeErr
	}
	return nil
}

func (l *controllerLease) enqueue(act controlAction) error {
	l.queueMu.Lock()
	if l.stopping {
		l.queueMu.Unlock()
		return ErrUnavailable
	}
	if act.kind == actionInput && act.input.Type == "pointer" && act.input.Kind == "move" {
		if n := len(l.queue); n > 0 {
			last := &l.queue[n-1]
			if last.kind == actionInput && last.input.Type == "pointer" && last.input.Kind == "move" &&
				last.input.Width == act.input.Width && last.input.Height == act.input.Height && last.input.Display == act.input.Display {
				last.input = act.input
				l.queueMu.Unlock()
				l.signalWake()
				return nil
			}
		}
	}
	if len(l.queue) >= l.maxPending {
		l.queueMu.Unlock()
		return ErrRateLimit
	}
	l.queue = append(l.queue, act)
	l.queueMu.Unlock()
	l.signalWake()
	return nil
}

func (l *controllerLease) popNext() (controlAction, bool) {
	l.queueMu.Lock()
	defer l.queueMu.Unlock()
	if l.stopping || len(l.queue) == 0 {
		return controlAction{}, false
	}
	act := l.queue[0]
	l.queue = l.queue[1:]
	return act, true
}

func (l *controllerLease) run() {
	hbStep := l.heartbeatTimeout / 5
	if hbStep < 5*time.Millisecond {
		hbStep = 5 * time.Millisecond
	}
	if hbStep > 250*time.Millisecond {
		hbStep = 250 * time.Millisecond
	}
	cbStep := l.clipboardPoll
	if cbStep < 5*time.Millisecond {
		cbStep = 5 * time.Millisecond
	}

	hbTicker := time.NewTicker(hbStep)
	defer hbTicker.Stop()
	cbTicker := time.NewTicker(cbStep)
	defer cbTicker.Stop()

	for {
		for {
			if l.isExpired(l.m.now()) {
				l.m.expireLease(l.session, l)
				return
			}
			act, ok := l.popNext()
			if !ok {
				break
			}
			if !l.executeAction(act) {
				return
			}
		}
		select {
		case <-l.stopCh:
			return
		case <-l.wakeCh:
		case <-hbTicker.C:
			if l.isExpired(l.m.now()) {
				l.m.expireLease(l.session, l)
				return
			}
		case <-cbTicker.C:
			if l.clipboardEnabled.Load() && l.clipboardAllowed.Load() {
				l.pollClipboard()
			}
		}
	}
}

func (l *controllerLease) executeAction(act controlAction) bool {
	if act.kind == actionInput && (act.input.Type == "pointer" || act.input.Type == "wheel") {
		w, h := l.m.displaySize(act.input.Display)
		if w > 0 && h > 0 && (act.input.Width != w || act.input.Height != h) {
			_ = l.releaseHeldInputs()
			l.session.sendError("stale_size", "Desktop dimensions changed; waiting for updated frame.")
			return true
		}
	}

	l.execMu.Lock()
	if l.revoked {
		l.execMu.Unlock()
		return false
	}

	switch act.kind {
	case actionInput:
		err := l.desktop.Apply(act.input)
		if err != nil {
			_ = l.desktop.Release()
			isSizeMismatch := strings.Contains(err.Error(), "size mismatch")
			l.execMu.Unlock()
			if isSizeMismatch {
				l.session.sendError("stale_size", err.Error())
				return true
			}
			if errors.Is(err, ErrInputBlocked) {
				// UIPI drops input while an elevated window has focus; keep the lease so control resumes once it closes.
				if now := time.Now(); now.Sub(l.lastBlockedNotice) >= inputBlockedNoticeInterval {
					l.lastBlockedNotice = now
					l.session.sendError("input_blocked", "An elevated window (such as Task Manager or a UAC prompt) is in the foreground on the remote computer, so Windows blocks remote input. Close it there, or turn on administrator mode on that computer (\"agenttree elevate\") to control elevated windows.")
				}
				return true
			}
			l.m.revokeSessionLeaseWithError(l.session, l, "input_failed", err.Error())
			return false
		}
		l.execMu.Unlock()
		return true

	case actionClipboardBaseline:
		if l.clipboardEnabled.Load() && l.clipboardAllowed.Load() {
			if text, err := l.desktop.ReadClipboard(); err == nil && validateClipboardText(text) == nil {
				l.lastClipboard = text
				l.hasBaseline = true
			} else {
				l.lastClipboard = ""
				l.hasBaseline = false
			}
		}
		l.execMu.Unlock()
		return true

	case actionClipboardGet:
		if !l.clipboardEnabled.Load() || !l.clipboardAllowed.Load() {
			l.execMu.Unlock()
			l.session.sendError("clipboard_disabled", "Clipboard sharing is not enabled.")
			return true
		}
		text, err := l.desktop.ReadClipboard()
		if err != nil {
			l.execMu.Unlock()
			l.session.sendError("clipboard_failed", "Could not read remote clipboard.")
			return true
		}
		if err := validateClipboardText(text); err != nil {
			l.execMu.Unlock()
			l.session.sendError("clipboard_invalid", "Remote clipboard content is not valid plain text.")
			return true
		}
		l.lastClipboard = text
		l.hasBaseline = true
		l.revision++
		rev := l.revision
		l.execMu.Unlock()
		l.session.sendClipboard(text, rev)
		return true

	case actionClipboardSet:
		if !l.clipboardEnabled.Load() || !l.clipboardAllowed.Load() {
			l.execMu.Unlock()
			l.session.sendError("clipboard_disabled", "Clipboard sharing is not enabled.")
			return true
		}
		needWrite := !l.hasBaseline || act.text != l.lastClipboard
		if !needWrite {
			if cur, err := l.desktop.ReadClipboard(); err != nil || cur != act.text {
				needWrite = true
			}
		}
		if needWrite {
			if err := l.desktop.WriteClipboard(act.text); err != nil {
				l.execMu.Unlock()
				l.session.sendError("clipboard_failed", "Could not update remote clipboard.")
				return true
			}
			l.lastClipboard = act.text
			l.hasBaseline = true
		}
		l.execMu.Unlock()
		l.session.sendAck(act.id)
		return true

	case actionFlush:
		close(act.done)
		l.execMu.Unlock()
		return true
	}

	l.execMu.Unlock()
	return true
}

func (l *controllerLease) pollClipboard() {
	l.execMu.Lock()
	if l.revoked || !l.clipboardEnabled.Load() || !l.clipboardAllowed.Load() {
		l.execMu.Unlock()
		return
	}
	text, err := l.desktop.ReadClipboard()
	if err != nil || validateClipboardText(text) != nil {
		l.execMu.Unlock()
		return
	}
	if !l.hasBaseline {
		l.lastClipboard = text
		l.hasBaseline = true
		l.execMu.Unlock()
		return
	}
	if text == l.lastClipboard {
		l.execMu.Unlock()
		return
	}
	l.lastClipboard = text
	l.revision++
	rev := l.revision
	l.execMu.Unlock()
	l.session.sendClipboard(text, rev)
}
