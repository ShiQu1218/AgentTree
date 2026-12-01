package screen

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// performWaitTimeout bounds how long Perform waits for control to be granted and for its inputs to be applied.
const (
	performWaitTimeout = 5 * time.Second
	// minPerformHeartbeat matches the lease's minimum heartbeat check interval.
	minPerformHeartbeat = 5 * time.Millisecond
)

var (
	ErrControlBusy  = errors.New("Someone else is controlling this screen.")
	ErrStaleScreen  = errors.New("The screen size changed. Take a new screenshot.")
	ErrNoScreenshot = errors.New("Take a screenshot first.")

	errControlEnded = errors.New("Screen control ended before the action finished.")
)

// Action is one agent-driven desktop action. Coordinates are pixels in the most recent screenshot.
type Action struct {
	Kind   string   `json:"action"`           // click, double_click, move, drag, scroll, key, type
	X      *int     `json:"x"`                // required for click, double_click, move, scroll and drag
	Y      *int     `json:"y"`                // required for click, double_click, move, scroll and drag
	X2     *int     `json:"x2"`               // required for drag
	Y2     *int     `json:"y2"`               // required for drag
	Button string   `json:"button,omitempty"` // left (default), right, middle
	DY     int      `json:"dy,omitempty"`     // scroll notches, positive = down
	Keys   []string `json:"keys,omitempty"`
	Text   string   `json:"text,omitempty"`
}

const (
	errPointerCoordsRequired = "x and y are required for this action."
	errDragCoordsRequired    = "x, y, x2 and y2 are required for drag."
)

// requireCoordinates reports an error when a pointer action is missing a coordinate it needs, so an omitted value
// can never silently become (0, 0).
func requireCoordinates(a Action) error {
	switch a.Kind {
	case "click", "double_click", "move", "scroll":
		if a.X == nil || a.Y == nil {
			return errors.New(errPointerCoordsRequired)
		}
	case "drag":
		if a.X == nil || a.Y == nil || a.X2 == nil || a.Y2 == nil {
			return errors.New(errDragCoordsRequired)
		}
	}
	return nil
}

// actionMapper converts screenshot pixels into normalized Input coordinates for the physical desktop.
type actionMapper struct {
	physW, physH int
	shotW, shotH int
}

func (p actionMapper) point(x, y int) (float64, float64, error) {
	if x < 0 || x >= p.shotW || y < 0 || y >= p.shotH {
		return 0, 0, fmt.Errorf("coordinates (%d, %d) are outside the %dx%d screenshot", x, y, p.shotW, p.shotH)
	}
	return float64(x) / float64(p.shotW), float64(y) / float64(p.shotH), nil
}

func (p actionMapper) pointer(kind string, x, y float64, button int) Input {
	return Input{Type: "pointer", Kind: kind, X: x, Y: y, Button: button, Width: p.physW, Height: p.physH}
}

func parseButton(name string) (int, error) {
	switch name {
	case "", "left":
		return 0, nil
	case "middle":
		return 1, nil
	case "right":
		return 2, nil
	default:
		return 0, fmt.Errorf("unsupported button %q", name)
	}
}

// buildInputs validates a and returns the full input sequence it expands to.
func buildInputs(a Action, p actionMapper) ([]Input, error) {
	if err := requireCoordinates(a); err != nil {
		return nil, err
	}
	var inputs []Input
	switch a.Kind {
	case "click", "double_click", "move", "scroll", "drag":
		x, y, err := p.point(*a.X, *a.Y)
		if err != nil {
			return nil, err
		}
		inputs, err = buildPointerInputs(a, p, x, y)
		if err != nil {
			return nil, err
		}
	case "key":
		if len(a.Keys) == 0 {
			return nil, errors.New("key action requires at least one key")
		}
		for _, code := range a.Keys {
			inputs = append(inputs, Input{Type: "key", Code: code, Down: true})
		}
		for i := len(a.Keys) - 1; i >= 0; i-- {
			inputs = append(inputs, Input{Type: "key", Code: a.Keys[i]})
		}
	case "type":
		inputs = []Input{{Type: "text", Text: a.Text}}
	default:
		return nil, fmt.Errorf("unsupported action %q", a.Kind)
	}
	for _, in := range inputs {
		if err := ValidateInput(in); err != nil {
			return nil, err
		}
	}
	return inputs, nil
}

func buildPointerInputs(a Action, p actionMapper, x, y float64) ([]Input, error) {
	switch a.Kind {
	case "move":
		return []Input{p.pointer("move", x, y, 0)}, nil
	case "scroll":
		if a.DY == 0 {
			return nil, errors.New("scroll action requires a non-zero dy")
		}
		return []Input{{Type: "wheel", X: x, Y: y, DY: float64(a.DY) * wheelDelta, Width: p.physW, Height: p.physH}}, nil
	case "drag":
		x2, y2, err := p.point(*a.X2, *a.Y2)
		if err != nil {
			return nil, err
		}
		return []Input{
			p.pointer("move", x, y, 0),
			p.pointer("down", x, y, 0),
			p.pointer("move", x2, y2, 0),
			p.pointer("up", x2, y2, 0),
		}, nil
	}
	button, err := parseButton(a.Button)
	if err != nil {
		return nil, err
	}
	click := []Input{p.pointer("move", x, y, 0), p.pointer("down", x, y, button), p.pointer("up", x, y, button)}
	if a.Kind == "double_click" {
		return append(click, click...), nil
	}
	return click, nil
}

// Perform applies one agent action to the desktop through a short-lived control lease. Pixel coordinates refer to the
// image returned by the most recent Screenshot (whose size it recorded); if the desktop size has changed since then
// it returns ErrStaleScreen. It never preempts another controller and releases its lease before returning.
func (m *Manager) Perform(ctx context.Context, a Action, _ int) error {
	m.mu.Lock()
	supported, allowed := m.supported, m.allowed
	m.mu.Unlock()
	if err := toolAvailability(supported, allowed); err != nil {
		return err
	}
	physW, physH := m.screenshotSize()
	shotW, shotH := m.returnedSize()
	if physW <= 0 || physH <= 0 || shotW <= 0 || shotH <= 0 {
		return ErrNoScreenshot
	}
	if curW, curH := m.currentSize(); curW != physW || curH != physH {
		return ErrStaleScreen
	}
	inputs, err := buildInputs(a, actionMapper{physW: physW, physH: physH, shotW: shotW, shotH: shotH})
	if err != nil {
		return err
	}

	s, err := m.openControl(ctx, false)
	if err != nil {
		return err
	}
	defer s.Close()
	defer func() { _ = s.HandleJSON([]byte(`{"type":"release"}`)) }()

	if err := s.HandleJSON([]byte(`{"type":"acquire"}`)); err != nil {
		return err
	}
	if err := waitForGrant(ctx, s); err != nil {
		return err
	}
	for _, in := range inputs {
		if err := s.handleInput(in); err != nil {
			return err
		}
	}
	return m.flushInputs(ctx, s)
}

// isCauseError reports whether msg is an error that explains a failed action. not_controller only says that the lease
// is already gone; the real cause arrives with or before the session's "released" message.
func isCauseError(msg ControlServerMessage) bool {
	return msg.Type == "error" && msg.Code != "not_controller"
}

func controlMessageError(msg ControlServerMessage) error {
	if msg.Code == "stale_size" {
		return ErrStaleScreen
	}
	return errors.New(msg.Message)
}

// waitForGrant reads session messages until the acquire request is granted or refused.
func waitForGrant(ctx context.Context, s *ControlSession) error {
	timer := time.NewTimer(performWaitTimeout)
	defer timer.Stop()
	for {
		select {
		case msg := <-s.Messages():
			switch {
			case msg.Type == "error":
				return controlMessageError(msg)
			case msg.Type == "control" && msg.State == "granted":
				return nil
			case msg.Type == "control" && msg.State == "busy":
				return ErrControlBusy
			case msg.Type == "control":
				return errControlEnded
			}
		case <-s.Done():
			return controlEndedError(ctx, nil)
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errControlEnded
		}
	}
}

// flushInputs waits until every queued input has been applied, keeping the lease alive meanwhile, and reports the
// first error the session produced.
func (m *Manager) flushInputs(ctx context.Context, s *ControlSession) error {
	// done stays nil when the lease is already gone. The loop then waits for the session's "released" message, because
	// a revoked lease sends its error (e.g. input_failed) only after it has been revoked.
	var done chan struct{}
	if lease, ok, _ := s.activeLease(); ok {
		flushed := make(chan struct{})
		if lease.enqueue(controlAction{kind: actionFlush, done: flushed}) == nil {
			done = flushed
		}
	}

	m.mu.Lock()
	heartbeatEvery := m.heartbeatTimeout / 2
	m.mu.Unlock()
	if heartbeatEvery < minPerformHeartbeat {
		heartbeatEvery = minPerformHeartbeat
	}
	heartbeat := time.NewTicker(heartbeatEvery)
	defer heartbeat.Stop()
	timer := time.NewTimer(performWaitTimeout)
	defer timer.Stop()

	var firstErr error
	for {
		select {
		case <-done:
			return errorOr(firstErr, drainControlError(s))
		case msg := <-s.Messages():
			if isCauseError(msg) && firstErr == nil {
				firstErr = controlMessageError(msg)
			}
			if msg.Type == "control" && msg.State == "released" {
				return controlEndedError(ctx, firstErr)
			}
		case <-heartbeat.C:
			s.handleHeartbeat(m.now())
		case <-s.Done():
			return controlEndedError(ctx, firstErr)
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errorOr(firstErr, errControlEnded)
		}
	}
}

// drainControlError drains already-queued session messages and returns the first error among them, if any.
func drainControlError(s *ControlSession) error {
	var first error
	for {
		select {
		case msg := <-s.Messages():
			if first == nil && isCauseError(msg) {
				first = controlMessageError(msg)
			}
		default:
			return first
		}
	}
}

// controlEndedError explains why the control session ended early: a cancelled ctx wins, then err, then the generic
// fallback.
func controlEndedError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return errorOr(err, errControlEnded)
}

func errorOr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}
