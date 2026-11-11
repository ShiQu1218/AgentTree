package server

import (
	"context"
	"net/http"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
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
		var settings struct {
			Allow *bool `json:"allowScreenView"`
		}
		if !decode(w, r, &settings) {
			return
		}
		if settings.Allow == nil {
			auth.Error(w, 400, "invalid", "Specify Allow screen view.")
			return
		}
		if err := s.o.Screen.SetAllowed(*settings.Allow); err != nil {
			fail(w, err)
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"allowScreenView": s.o.Screen.Allowed()})
}

func (s *server) screenWS(w http.ResponseWriter, r *http.Request) {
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
