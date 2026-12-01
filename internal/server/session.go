package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/coder/websocket"
)

func (s *server) sessionWS(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckOrigin(w, r) {
		return
	}
	policy := r.Context()
	if !auth.IsLoopback(r) {
		// Remote terminals close as soon as Allow access leaves "on"; loopback ones never do.
		var stop func()
		var ok bool
		if s.o.Access != nil {
			policy, stop, ok = s.o.Access.WatchShellAccess(r.Context())
		}
		if !ok {
			auth.Error(w, 403, "remote_terminal_disabled", "Remote terminal access requires Allow access to be on on this computer.")
			return
		}
		defer stop()
	}
	id := r.PathValue("id")
	if !nodeIDPattern.MatchString(id) {
		auth.Error(w, 400, "invalid", "The session ID is not valid.")
		return
	}
	if s.o.Sessions == nil {
		auth.Error(w, 404, "not_found", "The terminal session does not exist. Start its agent first.")
		return
	}
	client, err := s.o.Sessions.Attach(id)
	if err != nil {
		auth.Error(w, 404, "not_found", err.Error())
		return
	}
	defer client.Close()
	// The shared auth policy above also accepts trusted peer requests without Origin.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(maxBodyBytes)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if !auth.IsLoopback(r) {
		go func() {
			select {
			case <-policy.Done():
				_ = c.Close(websocket.StatusGoingAway, "Remote terminal access was turned off on this computer.")
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	go func() {
		defer cancel()
		for {
			kind, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageBinary {
				_, err = client.Write(data)
			} else {
				var msg struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(data, &msg) != nil || msg.Type != "resize" {
					_ = c.Close(websocket.StatusPolicyViolation, "Expected a resize control message.")
					return
				}
				err = client.Resize(msg.Cols, msg.Rows)
			}
			if err != nil {
				if info, ok := s.o.Sessions.Info(id); ok && !info.Running {
					continue
				}
				_ = c.Close(websocket.StatusPolicyViolation, err.Error())
				return
			}
		}
	}()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-client.Dropped:
			_ = c.Close(websocket.StatusTryAgainLater, "The terminal viewer could not keep up. Reconnect for replay.")
			return
		case <-ping.C:
			deadline, done := context.WithTimeout(ctx, 5*time.Second)
			err = c.Ping(deadline)
			done()
			if err != nil {
				return
			}
		case event := <-client.Events:
			kind := websocket.MessageBinary
			data := event.Data
			if event.Exit != nil {
				kind = websocket.MessageText
				data, _ = json.Marshal(map[string]any{"type": "exit", "code": *event.Exit})
			}
			deadline, done := context.WithTimeout(ctx, 10*time.Second)
			err = c.Write(deadline, kind, data)
			done()
			if err != nil {
				return
			}
			if event.Exit != nil {
				_ = c.Close(websocket.StatusNormalClosure, "The terminal program exited.")
				return
			}
		}
	}
}
