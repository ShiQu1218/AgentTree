package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
	"github.com/coder/websocket"
)

type fakeServerDesktop struct {
	mu         sync.Mutex
	inputs     []screen.Input
	releases   int
	closes     int
	clipboard  string
	appliedCh  chan screen.Input
	releasedCh chan struct{}
}

func newFakeServerDesktop() *fakeServerDesktop {
	return &fakeServerDesktop{
		appliedCh:  make(chan screen.Input, 32),
		releasedCh: make(chan struct{}, 8),
	}
}

func (f *fakeServerDesktop) Apply(in screen.Input) error {
	f.mu.Lock()
	f.inputs = append(f.inputs, in)
	f.mu.Unlock()
	select {
	case f.appliedCh <- in:
	default:
	}
	return nil
}

func (f *fakeServerDesktop) Release() error {
	f.mu.Lock()
	f.releases++
	f.mu.Unlock()
	select {
	case f.releasedCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakeServerDesktop) ReadClipboard() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipboard, nil
}

func (f *fakeServerDesktop) WriteClipboard(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clipboard = text
	return nil
}

func (f *fakeServerDesktop) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return nil
}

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
	api := auth.Middleware(auth.Config{
		Mode:     mode,
		Token:    "secret",
		Hosts:    func() []string { return []string{"screen.test"} },
		Source:   &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": 9}},
		SelfUser: func() int64 { return 7 },
		Peer:     func(token string) (string, bool) { return "", false },
	})(h)
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv
}

func TestScreenAuthAndOrigin(t *testing.T) {
	m := screenManager(t)
	routes := []string{
		"/api/v1/m/self/screen/ws",
		"/api/v1/m/self/screen/stream/ws",
		"/api/v1/m/self/screen/control/ws",
		"/api/v1/local/screen/ws",
		"/api/v1/local/screen/stream/ws",
		"/api/v1/local/screen/control/ws",
	}
	for _, route := range routes {
		for _, tc := range []struct {
			name, token, origin, upgrade string
			mode                         auth.Mode
			status                       int
		}{
			{"no token", "", "http://screen.test", "websocket", auth.Loopback, 401},
			{"wrong origin", "secret", "http://evil.test", "websocket", auth.Loopback, 403},
			{"multiple upgrades", "secret", "http://evil.test", "h2c, websocket", auth.Loopback, 403},
			{"foreign user", "", "", "websocket", auth.Tailnet, 403},
			{"unlisted cloudflare peer", "", "", "websocket", auth.Cloudflare, 403},
		} {
			t.Run(route+"_"+tc.name, func(t *testing.T) {
				srv := screenServer(t, tc.mode, m)
				req, _ := http.NewRequest("GET", srv.URL+route, nil)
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
					t.Fatalf("%s: status %d, want %d", route, res.StatusCode, tc.status)
				}
			})
		}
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
	api := auth.Middleware(auth.Config{Mode: auth.Tailnet, Hosts: func() []string { return []string{"screen.test"} }, Source: &tailnettest.Fake{Users: map[string]int64{"100.64.0.2": 7}}, SelfUser: func() int64 { return 7 }})(h)
	for _, method := range []string{"GET", "PATCH"} {
		r := httptest.NewRequest(method, "http://screen.test/api/v1/local/screen/settings", strings.NewReader(`{"allowScreenView":false,"allowScreenControl":true}`))
		r.RemoteAddr = "100.64.0.2:1234"
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != 403 || !m.Allowed() || m.ControlAllowed() {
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

func TestScreenStreamWebSocketHelloFramePairingAndReadOnly(t *testing.T) {
	m := screenManager(t)
	m.SetNative(func(ctx context.Context) <-chan screen.Frame {
		ch := make(chan screen.Frame)
		go func() {
			defer close(ch)
			select {
			case ch <- screen.Frame{JPEG: []byte("paired-jpeg"), Width: 2560, Height: 1440}:
			case <-ctx.Done():
				return
			}
			<-ctx.Done()
		}()
		return ch
	}, nil)
	srv := screenServer(t, auth.Loopback, m)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, srv.URL+"/api/v1/m/self/screen/stream/ws", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: hostTransport{}},
		HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}, "Origin": []string{"http://screen.test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	// 1. First message must be hello JSON.
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("hello read: %v (type %v)", err, typ)
	}
	var hello struct {
		Type    string `json:"type"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(data, &hello); err != nil || hello.Type != "hello" || hello.Version != 1 {
		t.Fatalf("hello payload = %s (%v)", data, err)
	}

	// 2. Second message must be frame metadata JSON followed immediately by binary JPEG.
	typ, data, err = conn.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("frame meta read: %v (type %v)", err, typ)
	}
	var meta struct {
		Type   string `json:"type"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if err := json.Unmarshal(data, &meta); err != nil || meta.Type != "frame" || meta.Width != 2560 || meta.Height != 1440 {
		t.Fatalf("frame meta = %s (%v)", data, err)
	}

	typ, data, err = conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(data) != "paired-jpeg" {
		t.Fatalf("frame binary = %q (%v)", data, err)
	}

	// 3. Stream socket is view-only and closes with PolicyViolation if client sends a message.
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("stream socket accepted client message: %v", err)
	}
}

func TestScreenControlWebSocketEndToEndWithFakeDesktop(t *testing.T) {
	m := screenManager(t)
	m.SetDesktopSize(1920, 1080)
	fakeDesk := newFakeServerDesktop()
	m.SetNative(nil, func() (screen.DesktopSession, error) {
		return fakeDesk, nil
	})
	srv := screenServer(t, auth.Loopback, m)
	client := &http.Client{Transport: hostTransport{}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Partial PATCH to enable allowScreenControl and allowClipboard without clearing allowScreenView.
	patchReq, _ := http.NewRequest("PATCH", srv.URL+"/api/v1/local/screen/settings", strings.NewReader(`{"allowScreenControl":true,"allowClipboard":true}`))
	patchReq.Host = "screen.test"
	patchReq.Header.Set("Authorization", "Bearer secret")
	patchRes, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var gotSettings screen.Settings
	_ = json.NewDecoder(patchRes.Body).Decode(&gotSettings)
	patchRes.Body.Close()
	if patchRes.StatusCode != 200 || !gotSettings.AllowScreenView || !gotSettings.AllowScreenControl || !gotSettings.AllowClipboard {
		t.Fatalf("PATCH settings status=%d, settings=%+v", patchRes.StatusCode, gotSettings)
	}

	dialControl := func() *websocket.Conn {
		c, _, err := websocket.Dial(ctx, srv.URL+"/api/v1/m/self/screen/control/ws", &websocket.DialOptions{
			HTTPClient: client,
			HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}, "Origin": []string{"http://screen.test"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	c1 := dialControl()
	defer c1.CloseNow()
	_, rawHello, err := c1.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var hello screen.ControlServerMessage
	if err := json.Unmarshal(rawHello, &hello); err != nil || hello.Type != "hello" || hello.ControlAllowed == nil || !*hello.ControlAllowed || hello.ClipboardAllowed == nil || !*hello.ClipboardAllowed {
		t.Fatalf("c1 hello = %s (%v)", rawHello, err)
	}

	// Acquire control on c1.
	if err := c1.Write(ctx, websocket.MessageText, []byte(`{"type":"acquire"}`)); err != nil {
		t.Fatal(err)
	}
	_, rawGrant, err := c1.Read(ctx)
	if err != nil || !strings.Contains(string(rawGrant), `"granted"`) {
		t.Fatalf("c1 grant = %s (%v)", rawGrant, err)
	}

	// Second client c2 gets busy.
	c2 := dialControl()
	defer c2.CloseNow()
	_, _, _ = c2.Read(ctx) // hello
	_ = c2.Write(ctx, websocket.MessageText, []byte(`{"type":"acquire"}`))
	_, rawBusy, err := c2.Read(ctx)
	if err != nil || !strings.Contains(string(rawBusy), `"busy"`) {
		t.Fatalf("c2 busy = %s (%v)", rawBusy, err)
	}

	// Send input and clipboard-set on c1.
	_ = c1.Write(ctx, websocket.MessageText, []byte(`{"type":"key","code":"KeyA","down":true}`))
	select {
	case in := <-fakeDesk.appliedCh:
		if in.Code != "KeyA" || !in.Down {
			t.Fatalf("applied input = %+v", in)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for key input")
	}

	_ = c1.Write(ctx, websocket.MessageText, []byte(`{"type":"clipboard-enable","enabled":true}`))
	_ = c1.Write(ctx, websocket.MessageText, []byte(`{"type":"clipboard-set","text":"測試貼上","id":"paste-1"}`))
	_, rawAck, err := c1.Read(ctx)
	if err != nil || !strings.Contains(string(rawAck), `"paste-1"`) {
		t.Fatalf("clipboard ack = %s (%v)", rawAck, err)
	}

	// Binary control message on c1 must be rejected with PolicyViolation and release keys.
	if err := c1.Write(ctx, websocket.MessageBinary, []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	_, _, err = c1.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected PolicyViolation for binary control message, got %v", err)
	}
	select {
	case <-fakeDesk.releasedCh:
	case <-ctx.Done():
		t.Fatal("desktop was not released after binary message disconnect")
	}
}

func TestScreenStreamAndVideoRejectUnknownDisplay(t *testing.T) {
	m := screenManager(t)
	m.SetDisplays(func() []screen.Display { return []screen.Display{{Index: 0, Width: 1920, Height: 1080, Primary: true}} }, nil)
	srv := screenServer(t, auth.Loopback, m)
	for _, path := range []string{
		"/api/v1/m/self/screen/stream/ws?display=1",
		"/api/v1/m/self/screen/stream/ws?display=-1",
		"/api/v1/m/self/screen/stream/ws?display=x",
		"/api/v1/m/self/screen/video/ws?width=1280&height=720&fps=30&display=3",
	} {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Host = "screen.test"
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", "http://screen.test")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("%s: status %d, want 400", path, res.StatusCode)
		}
	}
}
