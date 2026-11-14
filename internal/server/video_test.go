package server

import (
	"context"
	"encoding/json"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVideoRouteRejectsInvalidBoundsAndOrigin(t *testing.T) {
	m := screenManager(t)
	h := New(Options{Screen: m, Info: func() Info { return Info{ID: "self"} }})
	for _, tc := range []struct {
		query, origin string
		status        int
	}{
		{"width=3840&height=2160&fps=61", "", 400},
		{"width=7680&height=4320&fps=60", "", 400},
		{"width=3840&height=2160&fps=60&format=unknown", "", 400},
		{"width=3840&height=2160&fps=60", "http://evil.test", 403},
	} {
		r := httptest.NewRequest("GET", "http://screen.test/api/v1/m/self/screen/video/ws?"+tc.query, nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v: %d", tc, w.Code)
		}
	}
}

func TestVideoStartupFailureReachesBrowser(t *testing.T) {
	m := screenManager(t)
	if err := m.SetAllowed(false); err != nil {
		t.Fatal(err)
	}
	srv := screenServer(t, auth.Loopback, m)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, format := range []string{"", "&format=annexb"} {
		conn, _, err := websocket.Dial(ctx, srv.URL+"/api/v1/m/self/screen/video/ws?width=3840&height=2160&fps=60"+format, &websocket.DialOptions{HTTPClient: &http.Client{Transport: hostTransport{}}, HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var msg map[string]string
		if err = json.Unmarshal(raw, &msg); err != nil || msg["type"] != "video_error" || msg["message"] == "" {
			t.Fatalf("startup error lost: %s %v", raw, err)
		}
	}
}
