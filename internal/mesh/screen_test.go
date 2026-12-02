package mesh_test

import (
	"context"
	"encoding/json"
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
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
	"github.com/coder/websocket"
)

type meshFakeDesktop struct {
	inputs chan screen.Input
}

func (f *meshFakeDesktop) Apply(in screen.Input) error {
	select {
	case f.inputs <- in:
	default:
	}
	return nil
}
func (f *meshFakeDesktop) Release() error                 { return nil }
func (f *meshFakeDesktop) ReadClipboard() (string, error) { return "", nil }
func (f *meshFakeDesktop) WriteClipboard(string) error    { return nil }
func (f *meshFakeDesktop) Close() error                   { return nil }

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
	peerAuth := auth.Middleware(auth.Config{Mode: auth.Tailnet, Hosts: func() []string { return []string{peerHost} }, Source: &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": 7}}, SelfUser: func() int64 { return 7 }})(api)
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

func TestScreenStreamAndControlWebSocketForwarding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mgr, err := screen.New(ctx, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	fakeDesk := &meshFakeDesktop{inputs: make(chan screen.Input, 4)}
	mgr.SetNative(func(ctx context.Context) <-chan screen.Frame {
		ch := make(chan screen.Frame)
		go func() {
			defer close(ch)
			select {
			case ch <- screen.Frame{JPEG: []byte("STREAM-JPEG"), Width: 1920, Height: 1080}:
			case <-ctx.Done():
				return
			}
			<-ctx.Done()
		}()
		return ch
	}, func() (screen.DesktopSession, error) {
		return fakeDesk, nil
	})
	tr := true
	if err := mgr.UpdateSettings(screen.SettingsPatch{AllowScreenControl: &tr}); err != nil {
		t.Fatal(err)
	}

	w := newWorld(t)
	st, err := store.Open(t.TempDir(), "nB", "beta", graph.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	api := server.New(server.Options{Store: st, Screen: mgr, Ping: 20 * time.Millisecond, Info: func() server.Info { return server.Info{ID: "nB", Protocol: server.Protocol} }})
	seen := make(chan *http.Request, 4)
	var peerHost string
	peerAuth := auth.Middleware(auth.Config{Mode: auth.Tailnet, Hosts: func() []string { return []string{peerHost} }, Source: &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": 7}}, SelfUser: func() int64 { return 7 }})(api)
	peer := w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/screen/") {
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

	// 1. Verify /screen/stream/ws forwarding and credential isolation.
	streamConn, _, err := websocket.Dial(ctx, front.URL+"/api/v1/m/nB/screen/stream/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer streamConn.CloseNow()

	if typ, raw, err := streamConn.Read(ctx); err != nil || typ != websocket.MessageText || !strings.Contains(string(raw), `"hello"`) {
		t.Fatalf("stream hello = %s (%v)", raw, err)
	}
	if typ, raw, err := streamConn.Read(ctx); err != nil || typ != websocket.MessageText || !strings.Contains(string(raw), `"frame"`) {
		t.Fatalf("stream frame meta = %s (%v)", raw, err)
	}
	if typ, raw, err := streamConn.Read(ctx); err != nil || typ != websocket.MessageBinary || string(raw) != "STREAM-JPEG" {
		t.Fatalf("stream frame jpeg = %q (%v)", raw, err)
	}
	rStream := <-seen
	if rStream.URL.Path != "/api/v1/local/screen/stream/ws" {
		t.Fatalf("stream path = %s", rStream.URL.Path)
	}
	for _, name := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site"} {
		if rStream.Header.Get(name) != "" {
			t.Fatalf("stream leaked %s", name)
		}
	}

	// 2. Verify /screen/control/ws forwarding, credential isolation, and input execution.
	ctrlConn, _, err := websocket.Dial(ctx, front.URL+"/api/v1/m/nB/screen/control/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer ctrlConn.CloseNow()

	_, rawHello, err := ctrlConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var hello screen.ControlServerMessage
	if err := json.Unmarshal(rawHello, &hello); err != nil || hello.Type != "hello" || hello.ControlAllowed == nil || !*hello.ControlAllowed {
		t.Fatalf("ctrl hello = %s (%v)", rawHello, err)
	}
	rCtrl := <-seen
	if rCtrl.URL.Path != "/api/v1/local/screen/control/ws" {
		t.Fatalf("control path = %s", rCtrl.URL.Path)
	}
	for _, name := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site"} {
		if rCtrl.Header.Get(name) != "" {
			t.Fatalf("control leaked %s", name)
		}
	}

	if err := ctrlConn.Write(ctx, websocket.MessageText, []byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	if _, rawGrant, err := ctrlConn.Read(ctx); err != nil || !strings.Contains(string(rawGrant), `"granted"`) {
		t.Fatalf("ctrl grant = %s (%v)", rawGrant, err)
	}
	if err := ctrlConn.Write(ctx, websocket.MessageText, []byte(`{"type":"key","code":"Enter","down":true}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case in := <-fakeDesk.inputs:
		if in.Code != "Enter" || !in.Down {
			t.Fatalf("forwarded input = %+v", in)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for forwarded input")
	}

	// 3. Cross-site Origin on stream and control routes must be rejected with 403 and never forwarded.
	for _, route := range []string{"/api/v1/m/nB/screen/stream/ws", "/api/v1/m/nB/screen/control/ws"} {
		req, _ := http.NewRequestWithContext(ctx, "GET", front.URL+route, nil)
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", "http://evil.test")
		req.Header.Set("Upgrade", "websocket")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("%s cross-site status %d", route, res.StatusCode)
		}
		select {
		case leaked := <-seen:
			t.Fatalf("forwarded cross-site socket to %s", leaked.URL.Path)
		default:
		}
	}
}
