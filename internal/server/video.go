package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/coder/websocket"
)

func (s *server) screenVideoWS(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckOrigin(w, r) {
		return
	}
	if s.o.Screen == nil {
		auth.Error(w, 503, "unavailable", "Screen view is unavailable.")
		return
	}
	o := screen.VideoOptions{}
	for k, p := range map[string]*int{"width": &o.Width, "height": &o.Height, "fps": &o.FPS} {
		n, err := strconv.Atoi(r.URL.Query().Get(k))
		if err != nil {
			auth.Error(w, 400, "invalid", "Specify integer width, height and fps.")
			return
		}
		*p = n
	}
	if err := o.Validate(); err != nil {
		auth.Error(w, 400, "invalid", err.Error())
		return
	}
	display, ok := s.screenDisplay(w, r)
	if !ok {
		return
	}
	format := r.URL.Query().Get("format")
	if format != "" && format != "annexb" {
		auth.Error(w, 400, "invalid", "Unknown video format.")
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	if format == "annexb" {
		s.screenAVC(c, r, o, display)
		return
	}
	ctx := c.CloseRead(r.Context())
	v, err := s.o.Screen.StartVideo(ctx, o, display)
	if err != nil {
		_ = writeWSJSON(ctx, c, map[string]string{"type": "video_error", "message": err.Error()})
		_ = c.Close(websocket.StatusPolicyViolation, "GPU video unavailable")
		return
	}
	defer v.Close()
	if err = writeWSJSON(ctx, c, map[string]any{"type": "video", "version": 1, "mime": "video/mp4; codecs=\"avc1.4D4034\"", "width": v.Width, "height": v.Height, "sourceWidth": v.SourceWidth, "sourceHeight": v.SourceHeight, "fps": v.FPS, "encoder": "NVENC H.264", "transport": "WebSocket/TCP"}); err != nil {
		return
	}
	go func() { <-ctx.Done(); v.Close() }()
	buf := make([]byte, 64<<10)
	for {
		n, e := v.Read(buf)
		if n > 0 {
			deadline, cancel := context.WithTimeout(ctx, time.Second)
			err = c.Write(deadline, websocket.MessageBinary, buf[:n])
			cancel()
			if err != nil {
				return
			}
		}
		if e != nil {
			_ = writeWSJSON(ctx, c, map[string]string{"type": "video_error", "message": v.Failure()})
			if e != io.EOF {
				_ = c.Close(websocket.StatusInternalError, "Video capture failed.")
			} else {
				_ = c.Close(websocket.StatusInternalError, "Encoder stopped. Check FFmpeg/NVENC support or use JPEG mode.")
			}
			return
		}
	}
}

func (s *server) screenAVC(c *websocket.Conn, r *http.Request, o screen.VideoOptions, display int) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	v, err := s.o.Screen.StartAVC(ctx, o, display)
	if err != nil {
		_ = writeWSJSON(ctx, c, map[string]string{"type": "video_error", "message": err.Error()})
		return
	}
	defer v.Close()
	go func() { <-ctx.Done(); v.Close() }()
	c.SetReadLimit(1024)
	go func() {
		defer cancel()
		last := time.Time{}
		for {
			kind, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Type string  `json:"type"`
				T    float64 `json:"t"`
			}
			if kind != websocket.MessageText || json.Unmarshal(raw, &msg) != nil || msg.Type != "ping" {
				return
			}
			if time.Since(last) < 200*time.Millisecond {
				continue
			}
			last = time.Now()
			if writeWSJSON(ctx, c, map[string]any{"type": "pong", "t": msg.T}) != nil {
				return
			}
		}
	}()
	if writeWSJSON(ctx, c, map[string]any{"type": "video", "version": 2, "format": "annexb", "codec": "avc1.4D4034", "width": v.Width, "height": v.Height, "sourceWidth": v.SourceWidth, "sourceHeight": v.SourceHeight, "fps": v.FPS}) != nil {
		return
	}
	var index uint64
	err = screen.ReadAVC(v, func(data []byte, key bool) error {
		packet := make([]byte, 9+len(data))
		if key {
			packet[0] = 1
		}
		binary.BigEndian.PutUint64(packet[1:9], index*1_000_000/uint64(o.FPS))
		index++
		copy(packet[9:], data)
		deadline, done := context.WithTimeout(ctx, 200*time.Millisecond)
		defer done()
		return c.Write(deadline, websocket.MessageBinary, packet)
	})
	if err != nil || ctx.Err() == nil {
		_ = writeWSJSON(ctx, c, map[string]string{"type": "video_error", "message": v.Failure()})
	}
}
