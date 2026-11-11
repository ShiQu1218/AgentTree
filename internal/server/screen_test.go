package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/coder/websocket"
)

func screenManager(t *testing.T) *screen.Manager {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, err := screen.New(ctx, t.TempDir(), true, func(ctx context.Context) <-chan []byte {
		ch := make(chan []byte)
		go func() {
			defer close(ch)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					select {
					case ch <- []byte("jpeg"):
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		return ch
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func screenServer(t *testing.T, mode auth.Mode, m *screen.Manager) *httptest.Server {
	t.Helper()
	h := New(Options{Screen: m, Info: func() Info { return Info{ID: "self"} }})
	api := auth.Middleware(auth.Config{Mode: mode, Token: "secret", Hosts: func() []string { return []string{"screen.test"} }, Source: &tailnet.Fake{Users: map[string]int64{"127.0.0.1": 9}}, SelfUser: func() int64 { return 7 }})(h)
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv
}

func TestScreenAuthAndOrigin(t *testing.T) {
	m := screenManager(t)
	for _, tc := range []struct {
		name, token, origin, upgrade string
		mode                         auth.Mode
		status                       int
	}{
		{"no token", "", "http://screen.test", "websocket", auth.Loopback, 401},
		{"wrong origin", "secret", "http://evil.test", "websocket", auth.Loopback, 403},
		{"multiple upgrades", "secret", "http://evil.test", "h2c, websocket", auth.Loopback, 403},
		{"foreign user", "", "", "websocket", auth.Tailnet, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := screenServer(t, tc.mode, m)
			req, _ := http.NewRequest("GET", srv.URL+"/api/v1/m/self/screen/ws", nil)
			req.Host = "screen.test"
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Upgrade", tc.upgrade)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != tc.status {
				t.Fatalf("status %d", res.StatusCode)
			}
		})
	}
}

func TestScreenSocketAndLocalSetting(t *testing.T) {
	m := screenManager(t)
	srv := screenServer(t, auth.Loopback, m)
	// The test transport changes Host because the listener uses an ephemeral port.
	client := &http.Client{Transport: hostTransport{}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, srv.URL+"/api/v1/m/self/screen/ws", &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}, "Origin": []string{"http://screen.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	typ, frame, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(frame) != "jpeg" {
		t.Fatalf("frame %q: %v", frame, err)
	}
	req, _ := http.NewRequest("PATCH", srv.URL+"/api/v1/local/screen/settings", strings.NewReader(`{"allowScreenView":false}`))
	req.Host = "screen.test"
	req.Header.Set("Authorization", "Bearer secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || m.Allowed() {
		t.Fatalf("disable status %d", res.StatusCode)
	}
	if _, _, err := conn.Read(ctx); err == nil {
		t.Fatal("disabled socket stayed open")
	}
	_, res, err = websocket.Dial(ctx, srv.URL+"/api/v1/m/self/screen/ws", &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}}})
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("disabled socket: %v", err)
	}
}

type hostTransport struct{}

func (hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.Host = "screen.test"
	return http.DefaultTransport.RoundTrip(out)
}

func TestScreenSettingRequiresAuthenticatedLoopback(t *testing.T) {
	m := screenManager(t)
	h := New(Options{Screen: m, Info: func() Info { return Info{ID: "self"} }})
	api := auth.Middleware(auth.Config{Mode: auth.Tailnet, Hosts: func() []string { return []string{"screen.test"} }, Source: &tailnet.Fake{Users: map[string]int64{"100.64.0.2": 7}}, SelfUser: func() int64 { return 7 }})(h)
	for _, method := range []string{"GET", "PATCH"} {
		r := httptest.NewRequest(method, "http://screen.test/api/v1/local/screen/settings", strings.NewReader(`{"allowScreenView":false}`))
		r.RemoteAddr = "100.64.0.2:1234"
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != 403 || !m.Allowed() {
			t.Fatalf("tailnet setting: %d", w.Code)
		}
	}
}

func TestScreenRejectsInputMessages(t *testing.T) {
	srv := screenServer(t, auth.Loopback, screenManager(t))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, srv.URL+"/api/v1/m/self/screen/ws", &websocket.DialOptions{HTTPClient: &http.Client{Transport: hostTransport{}}, HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"key":"a"}`)); err != nil {
		t.Fatal(err)
	}
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("input was accepted: %v", err)
	}
}
