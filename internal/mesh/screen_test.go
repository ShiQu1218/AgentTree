package mesh_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/store"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/coder/websocket"
)

func TestScreenWebSocketForwarding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mgr, err := screen.New(ctx, t.TempDir(), true, func(ctx context.Context) <-chan []byte {
		ch := make(chan []byte)
		go func() {
			defer close(ch)
			select {
			case ch <- []byte("JPEG"):
			case <-ctx.Done():
				return
			}
			<-ctx.Done()
		}()
		return ch
	})
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	st, err := store.Open(t.TempDir(), "nB", "beta", graph.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	api := server.New(server.Options{Store: st, Screen: mgr, Ping: 20 * time.Millisecond, Info: func() server.Info { return server.Info{ID: "nB", Protocol: server.Protocol} }})
	seen := make(chan *http.Request, 1)
	var peerHost string
	peerAuth := auth.Middleware(auth.Config{Mode: auth.Tailnet, Hosts: func() []string { return []string{peerHost} }, Source: &tailnet.Fake{Users: map[string]int64{"127.0.0.1": 7}}, SelfUser: func() int64 { return 7 }})(api)
	peer := w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/screen/ws") {
			seen <- r.Clone(ctx)
		}
		peerAuth.ServeHTTP(rw, r)
	}))
	peerHost = strings.TrimPrefix(peer.URL, "http://")
	m := w.start(fakeWith(machine("nB", 7)), "")
	eventually(t, "peer online", func() bool { return state(m, "nB") == "online" })
	frontAPI := server.New(server.Options{Peers: m, Info: func() server.Info { return server.Info{ID: "self"} }})
	var frontHost string
	front := httptest.NewServer(auth.Middleware(auth.Config{Mode: auth.Loopback, Token: "secret", Hosts: func() []string { return []string{frontHost} }})(frontAPI))
	defer front.Close()
	frontHost = strings.TrimPrefix(front.URL, "http://")
	headers := http.Header{"Authorization": []string{"Bearer secret"}, "Cookie": []string{"agenttree_token=secret"}, "Origin": []string{front.URL}, "Sec-Fetch-Site": []string{"same-origin"}}
	conn, _, err := websocket.Dial(ctx, front.URL+"/api/v1/m/nB/screen/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(data) != "JPEG" {
		t.Fatalf("frame %q: %v", data, err)
	}
	r := <-seen
	if r.URL.Path != "/api/v1/local/screen/ws" {
		t.Fatalf("path %s", r.URL.Path)
	}
	for _, name := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site"} {
		if r.Header.Get(name) != "" {
			t.Fatalf("leaked %s", name)
		}
	}
	// A quiet upgraded stream survives the mesh's ordinary idle limit.
	conn.CloseRead(ctx)
	time.Sleep(2 * idle)
	if err := conn.Ping(ctx); err != nil {
		t.Fatalf("quiet forwarded socket: %v", err)
	}
	for _, upgrade := range []string{"websocket", "h2c, websocket"} {
		req, _ := http.NewRequestWithContext(ctx, "GET", front.URL+"/api/v1/m/nB/screen/ws", nil)
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", "http://evil.test")
		req.Header.Set("Upgrade", upgrade)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("cross-site status %d", res.StatusCode)
		}
		select {
		case <-seen:
			t.Fatal("forwarded a cross-site socket")
		default:
		}
	}
}
