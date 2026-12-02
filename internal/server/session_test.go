package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/session"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
	"github.com/coder/websocket"
)

func TestWSShellHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_WS_HELPER") != "1" {
		return
	}
	// Echo exact bytes; a shell is unnecessary for the transport tests.
	b := make([]byte, 1024)
	for {
		n, err := os.Stdin.Read(b)
		if n > 0 {
			os.Stdout.Write(append([]byte("RECEIVED:"), b[:n]...))
			if strings.Contains(string(b[:n]), "exit") {
				os.Exit(7)
			}
		}
		if err != nil {
			return
		}
	}
}

func wsManager(t *testing.T) *session.Manager {
	t.Helper()
	m := session.New(context.Background())
	t.Cleanup(m.Shutdown)
	exe, _ := os.Executable()
	if err := m.Open("abc", session.Spec{Command: []string{exe, "-test.run=TestWSShellHelper"}, Env: append(os.Environ(), "AGENTTREE_WS_HELPER=1"), Cols: 80, Rows: 25}); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSessionWebSocketSecurity(t *testing.T) {
	m := wsManager(t)
	for _, tc := range []struct {
		name                 string
		mode                 auth.Mode
		token, origin, fetch string
		path                 string
		status               int
		foreign              bool
	}{
		{name: "no token", status: 401},
		{name: "wrong origin", token: "secret", origin: "http://evil.example", status: 403},
		{name: "cross site fetch", token: "secret", fetch: "cross-site", status: 403},
		{name: "foreign user", mode: auth.Tailnet, foreign: true, status: 403},
		{name: "unknown", token: "secret", path: "missing", status: 404},
		{name: "local unknown", token: "secret", path: "local", status: 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := New(Options{Sessions: m, Info: func() Info { return Info{ID: "nA"} }})
			srv := httptest.NewUnstartedServer(nil)
			cfg := auth.Config{Mode: tc.mode, Token: "secret", Hosts: func() []string { return []string{srv.Listener.Addr().String()} }, Source: &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": 9}}, SelfUser: func() int64 { return 7 }}
			srv.Config.Handler = auth.Middleware(cfg)(api)
			srv.Start()
			defer srv.Close()
			headers := http.Header{}
			if tc.token != "" {
				headers.Set("Cookie", auth.CookieName+"="+tc.token)
			}
			headers.Set("Origin", tc.origin)
			headers.Set("Sec-Fetch-Site", tc.fetch)
			id := tc.path
			if id == "" {
				id = "abc"
			}
			path := "/api/v1/m/nA/sessions/" + id + "/ws"
			if id == "local" {
				path = "/api/v1/local/sessions/missing/ws"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+path, &websocket.DialOptions{HTTPHeader: headers})
			if c != nil {
				c.CloseNow()
			}
			if err == nil || res == nil || res.StatusCode != tc.status {
				t.Fatalf("status %v, error %v", res, err)
			}
		})
	}
}

func TestSessionWebSocketRoundTripAndOriginBeforeForward(t *testing.T) {
	m := wsManager(t)
	f := newFixture(t, func(o *Options) { o.Sessions = m; o.Access, _ = access.New(t.TempDir(), self) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/api/v1/m/"+self+"/sessions/abc/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {f.srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	control, _ := json.Marshal(map[string]any{"type": "resize", "cols": 100, "rows": 30})
	if err = c.Write(ctx, websocket.MessageText, control); err != nil {
		t.Fatal(err)
	}
	if err = c.Write(ctx, websocket.MessageBinary, []byte("hello\r\n")); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for !strings.Contains(output.String(), "RECEIVED:hello") {
		kind, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			output.Write(b)
		}
	}
	info, _ := m.Info("abc")
	if info.Cols != 100 || info.Rows != 30 {
		t.Fatalf("resize: %+v", info)
	}
	c.CloseNow()
	// Detaching must leave the process and replay alive.
	client, err := m.Attach("abc")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if e := <-client.Events; !strings.Contains(string(e.Data), "hello") {
		t.Fatal("missing replay")
	}
	called := false
	req := httptest.NewRequest("GET", "/api/v1/m/nB/sessions/abc/ws", nil)
	req.Header.Set("Origin", "http://evil.example")
	w := httptest.NewRecorder()
	New(Options{Peers: peerPeers(&called), Info: func() Info { return Info{ID: self} }}).ServeHTTP(w, req)
	if w.Code != 403 || called {
		t.Fatalf("status %d, forwarded %v", w.Code, called)
	}
}

func peerPeers(called *bool) *fakePeers {
	return &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { *called = true })}
}

func TestSessionInvalidControl(t *testing.T) {
	for _, msg := range []string{`{"type":"resize","cols":0,"rows":20}`, `{"type":"execute"}`, `bad`} {
		t.Run(msg, func(t *testing.T) {
			m := wsManager(t)
			f := newFixture(t, func(o *Options) { o.Sessions = m; o.Access, _ = access.New(t.TempDir(), self) })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/api/v1/local/sessions/abc/ws", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			c.Write(ctx, websocket.MessageText, []byte(msg))
			for {
				_, _, err = c.Read(ctx)
				if err != nil {
					break
				}
			}
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("close: %v", err)
			}
		})
	}
}

func TestSessionExitAndReplay(t *testing.T) {
	m := wsManager(t)
	f := newFixture(t, func(o *Options) { o.Sessions = m; o.Access, _ = access.New(t.TempDir(), self) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/api/v1/local/sessions/abc/ws"
	for i := 0; i < 2; i++ {
		c, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err = c.Write(ctx, websocket.MessageBinary, []byte("exit\r\n")); err != nil {
				t.Fatal(err)
			}
		} else {
			c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":90,"rows":20}`))
		}
		var output strings.Builder
		for {
			kind, data, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if kind == websocket.MessageText {
				var exit struct {
					Type string
					Code int
				}
				if json.Unmarshal(data, &exit) != nil || exit.Type != "exit" || exit.Code != 7 {
					t.Fatalf("exit %s", data)
				}
				break
			}
			output.Write(data)
		}
		if !strings.Contains(output.String(), "RECEIVED:exit") {
			t.Fatalf("output %q", output.String())
		}
		c.CloseNow()
	}
}

func TestTurningOffAccessDisconnectsRemoteTerminalsOnly(t *testing.T) {
	for _, mode := range []string{"off", "folders"} {
		t.Run(mode, func(t *testing.T) {
			m := wsManager(t)
			dir := t.TempDir()
			manager, err := access.New(dir, self)
			if err != nil {
				t.Fatal(err)
			}
			remote := newFixture(t, func(o *Options) { o.Sessions = m; o.Access = manager })
			api := New(Options{Sessions: m, Access: manager, Info: func() Info { return Info{ID: self} }})
			loop := httptest.NewUnstartedServer(nil)
			loop.Config.Handler = auth.Middleware(auth.Config{Mode: auth.Loopback, Token: "secret", Hosts: func() []string { return []string{loop.Listener.Addr().String()} }})(api)
			loop.Start()
			defer loop.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			dial := func(base string, headers http.Header) *websocket.Conn {
				c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/api/v1/m/"+self+"/sessions/abc/ws", &websocket.DialOptions{HTTPHeader: headers})
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			remoteConn := dial(remote.srv.URL, http.Header{"Origin": {remote.srv.URL}})
			defer remoteConn.CloseNow()
			loopConn := dial(loop.URL, http.Header{"Cookie": {auth.CookieName + "=secret"}})
			defer loopConn.CloseNow()
			settings := manager.Settings()
			settings.Mode = mode
			if mode == "folders" {
				settings.Folders = []string{t.TempDir()}
			}
			if err := manager.SetSettings(settings); err != nil {
				t.Fatal(err)
			}
			for {
				if _, _, err := remoteConn.Read(ctx); err != nil {
					if status := websocket.CloseStatus(err); status != websocket.StatusGoingAway {
						t.Fatalf("remote close status %v: %v", status, err)
					}
					break
				}
			}
			if err := loopConn.Write(ctx, websocket.MessageBinary, []byte("still\r\n")); err != nil {
				t.Fatal(err)
			}
			var output strings.Builder
			for !strings.Contains(output.String(), "RECEIVED:still") {
				_, b, err := loopConn.Read(ctx)
				if err != nil {
					t.Fatalf("loopback terminal disconnected: %v", err)
				}
				output.Write(b)
			}
		})
	}
}
