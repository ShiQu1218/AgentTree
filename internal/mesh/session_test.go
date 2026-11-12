package mesh_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/session"
	"github.com/coder/websocket"
)

func TestForwardPTYHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_FORWARD_HELPER") != "1" {
		return
	}
	b := make([]byte, 1024)
	for {
		n, err := os.Stdin.Read(b)
		if n > 0 {
			os.Stdout.Write(append([]byte("FORWARDED:"), b[:n]...))
		}
		if err != nil {
			return
		}
	}
}

func TestForwardSessionUpgrade(t *testing.T) {
	w := newWorld(t)
	m := session.New(context.Background())
	defer m.Shutdown()
	exe, _ := os.Executable()
	if err := m.Open("abc", session.Spec{Command: []string{exe, "-test.run=TestForwardPTYHelper"}, Env: append(os.Environ(), "AGENTTREE_FORWARD_HELPER=1"), Cols: 80, Rows: 25}); err != nil {
		t.Fatal(err)
	}
	policy, err := access.New(t.TempDir(), "nB")
	if err != nil {
		t.Fatal(err)
	}
	api := server.New(server.Options{Sessions: m, Access: policy, Ping: 20 * time.Millisecond, Info: func() server.Info { return server.Info{ID: "nB", Protocol: server.Protocol} }})
	received := make(chan http.Header, 1)
	peer := w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ws") {
			received <- r.Header.Clone()
			if r.URL.Path != "/api/v1/local/sessions/abc/ws" {
				t.Errorf("path %s", r.URL.Path)
			}
		}
		api.ServeHTTP(rw, r)
	}))
	_ = peer
	peers := w.start(fakeWith(machine("nB", 7)), "")
	eventually(t, "peer online", func() bool { return state(peers, "nB") == "online" })
	front := httptest.NewUnstartedServer(nil)
	handler := server.New(server.Options{Peers: peers, Info: func() server.Info { return server.Info{ID: "nA"} }})
	front.Config.Handler = auth.Middleware(auth.Config{Mode: auth.Loopback, Token: "secret", Hosts: func() []string { return []string{front.Listener.Addr().String()} }})(handler)
	front.Start()
	defer front.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	headers := http.Header{"Origin": {front.URL}, "Cookie": {auth.CookieName + "=secret"}, "Authorization": {"Bearer secret"}, "Sec-Fetch-Site": {"same-origin"}}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/api/v1/m/nB/sessions/abc/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	h := <-received
	for _, name := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site"} {
		if h.Get(name) != "" {
			t.Fatalf("leaked %s", name)
		}
	}
	if err = c.Write(ctx, websocket.MessageBinary, []byte("hello\r\n")); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for !strings.Contains(output.String(), "FORWARDED:hello") {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		output.Write(b)
	}
	// A transport response-header timeout and a mesh SSE idle limit must not end an upgraded socket.
	go func() {
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}()
	time.Sleep(21 * time.Second)
	if err = c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
}
