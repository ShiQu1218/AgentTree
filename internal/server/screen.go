package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/coder/websocket"
)

func (s *server) screenSettings(w http.ResponseWriter, r *http.Request) {
	if !auth.IsLoopback(r) {
		auth.Error(w, 403, "local_only", "Change screen view settings on this computer's loopback canvas.")
		return
	}
	if s.o.Screen == nil {
		auth.Error(w, 503, "unavailable", "Screen view is not available.")
		return
	}
	if r.Method == http.MethodPatch {
		var patch screen.SettingsPatch
		if !decode(w, r, &patch) {
			return
		}
		if patch.AllowScreenView == nil && patch.AllowScreenControl == nil && patch.AllowClipboard == nil {
			auth.Error(w, 400, "invalid", "Specify screen settings.")
			return
		}
		if err := s.o.Screen.UpdateSettings(patch); err != nil {
			fail(w, err)
			return
		}
	}
	writeJSON(w, 200, s.o.Screen.Settings())
}

func (s *server) screenWS(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckOrigin(w, r) {
		return
	}
	if s.o.Screen == nil {
		auth.Error(w, 503, "unavailable", "Screen view is not available.")
		return
	}
	frames, stop, err := s.o.Screen.Subscribe()
	if err != nil {
		auth.Error(w, 403, "screen_unavailable", "Screen view is disabled or not supported on this system.")
		return
	}
	defer stop()
	// Origin is checked by auth.Middleware before forwarding strips browser headers.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context()) // View-only: no application messages are accepted.
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Ping(deadline)
			cancel()
			if err != nil {
				return
			}
		case frame, ok := <-frames:
			if !ok {
				_ = conn.Close(websocket.StatusGoingAway, "Screen view is unavailable.")
				return
			}
			deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Write(deadline, websocket.MessageBinary, frame)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// screenDisplay parses the optional display query parameter; absent means the primary monitor.
func (s *server) screenDisplay(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("display")
	if raw == "" {
		return 0, true
	}
	index, err := strconv.Atoi(raw)
	if err != nil || index < 0 || !s.o.Screen.ValidDisplay(index) {
		auth.Error(w, 400, "invalid", "Unknown display.")
		return 0, false
	}
	return index, true
}

func (s *server) screenStreamWS(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckOrigin(w, r) {
		return
	}
	if s.o.Screen == nil {
		auth.Error(w, 503, "unavailable", "Screen view is not available.")
		return
	}
	display, ok := s.screenDisplay(w, r)
	if !ok {
		return
	}
	frames, stop, err := s.o.Screen.SubscribeDisplayFrames(display)
	if err != nil {
		auth.Error(w, 403, "screen_unavailable", "Screen view is disabled or not supported on this system.")
		return
	}
	defer stop()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context()) // Stream socket is view-only; control uses /screen/control/ws.

	if err := writeWSJSON(ctx, conn, map[string]any{"type": "hello", "version": screen.ProtocolVersion}); err != nil {
		return
	}

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Ping(deadline)
			cancel()
			if err != nil {
				return
			}
		case frame, ok := <-frames:
			if !ok {
				_ = conn.Close(websocket.StatusGoingAway, "Screen view is unavailable.")
				return
			}
			// Single writer guarantees metadata and JPEG binary frame are never interleaved.
			if err := writeWSJSON(ctx, conn, map[string]any{
				"type":   "frame",
				"width":  frame.Width,
				"height": frame.Height,
			}); err != nil {
				return
			}
			deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Write(deadline, websocket.MessageBinary, frame.JPEG)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (s *server) screenControlWS(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckOrigin(w, r) {
		return
	}
	if s.o.Screen == nil {
		auth.Error(w, 503, "unavailable", "Screen view is not available.")
		return
	}
	session, err := s.o.Screen.OpenControl(r.Context())
	if err != nil {
		auth.Error(w, 403, "screen_unavailable", "Screen view is disabled or not supported on this system.")
		return
	}
	defer session.Close()

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(screen.MaxControlJSONBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	policyViolation := make(chan string, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				cancel()
				return
			}
			if kind != websocket.MessageText {
				select {
				case policyViolation <- "Binary control messages are not accepted.":
				default:
				}
				return
			}
			if err := session.HandleJSON(data); err != nil {
				select {
				case policyViolation <- err.Error():
				default:
				}
				return
			}
		}
	}()

	flushPending := func() {
		for {
			select {
			case msg := <-session.Messages():
				_ = writeWSJSON(r.Context(), conn, msg)
			default:
				return
			}
		}
	}

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-policyViolation:
			flushPending()
			_ = conn.Close(websocket.StatusPolicyViolation, reason)
			return
		case <-session.Done():
			flushPending()
			_ = conn.Close(websocket.StatusGoingAway, "Screen control session closed.")
			return
		case <-ping.C:
			deadline, done := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Ping(deadline)
			done()
			if err != nil {
				return
			}
		case msg := <-session.Messages():
			if err := writeWSJSON(ctx, conn, msg); err != nil {
				return
			}
		}
	}
}

func writeWSJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(deadline, websocket.MessageText, raw)
}
