package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

const fast = 20 * time.Millisecond

// testSetup registers extra node types on every daemon a test starts.
var testSetup func(ctx context.Context, c Core) error

var web = fstest.MapFS{
	"index.html":    {Data: []byte("<html>canvas</html>")},
	"assets/app.js": {Data: []byte("console.log(1)")},
}

// freePort returns a port free on both addresses a test daemon binds (loopback
// and its fake tailnet address). It is drawn from below every OS's ephemeral
// range (Linux 32768+, Windows and macOS 49152+): a port the kernel handed out
// for ":0" is free again once probed, and the kernel may give it to any other
// socket before the daemon binds it, failing with "address already in use".
func freePort(t *testing.T) int {
	t.Helper()
	for range 200 {
		port := 20000 + rand.IntN(12000)
		if bindable("127.0.0.1", port) && bindable("127.0.0.2", port) {
			return port
		}
	}
	t.Fatal("no free port below the ephemeral range")
	return 0
}

func bindable(ip string, port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func mach(id, name, ip string) tailnet.Machine {
	return tailnet.Machine{ID: id, Name: name, DNSName: name + ".example.ts.net", OS: "linux", IP: ip, UserID: 7, Online: true}
}

func users(id int64) map[string]int64 {
	// The source address of a loopback connection differs between systems.
	return map[string]int64{"127.0.0.1": id, "127.0.0.2": id, "127.0.0.3": id, "127.0.0.4": id}
}

type running struct {
	t     *testing.T
	url   string // loopback base URL
	token string
	dir   string
	stop  func()
	err   chan error
	ready chan string
}

// start runs a daemon and waits until it is serving.
func start(t *testing.T, fake *tailnettest.Fake, port int, dir string, edit ...func(*Options)) *running {
	t.Helper()
	r := launch(t, fake, port, dir, edit...)
	select {
	case r.url = <-r.ready:
	case err := <-r.err:
		t.Fatalf("daemon stopped before it was ready: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not become ready")
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	r.token = string(raw)
	return r
}

func launch(t *testing.T, fake *tailnettest.Fake, port int, dir string, edit ...func(*Options)) *running {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	r := &running{t: t, dir: dir, err: make(chan error, 1), ready: ready}
	done := make(chan struct{})
	go func() {
		status, _ := fake.Status(ctx)
		transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 2 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(status.Self.IP)}}).DialContext, ResponseHeaderTimeout: 5 * time.Second}
		defer transport.CloseIdleConnections()
		o := Options{
			DataDir: dir, Port: port, LoopbackAddr: "127.0.0.1:0", Source: fake, Web: web, Version: "test",
			Retry: fast, Poll: fast, Idle: 300 * time.Millisecond, Ping: fast,
			Ready:      func(u string) { ready <- u },
			Setup:      testSetup,
			PeerClient: &http.Client{Transport: transport},
		}
		for _, f := range edit {
			f(&o)
		}
		r.err <- Run(ctx, o)
		close(done)
	}()
	stopped := false
	r.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(r.stop)
	return r
}

func (r *running) do(method, path, body string) (int, []byte) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+r.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func (r *running) machines() []server.Machine {
	r.t.Helper()
	status, raw := r.do("GET", "/api/v1/machines", "")
	var list []server.Machine
	if err := json.Unmarshal(raw, &list); err != nil || status != 200 {
		r.t.Fatalf("machines: status %d, body %s", status, raw)
	}
	return list
}

func (r *running) events() <-chan event.Event {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", r.url+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		r.t.Fatalf("events: %v", err)
	}
	ch := make(chan event.Event, 256)
	go func() {
		defer res.Body.Close()
		_ = event.Read(res.Body, time.Minute, func(e event.Event) { ch <- e })
		close(ch)
	}()
	return ch
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitEvent(t *testing.T, ch <-chan event.Event, what string, match func(event.Event) bool) event.Event {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed while waiting for %s", what)
			}
			if match(e) {
				return e
			}
		case <-deadline:
			t.Fatalf("no event: %s", what)
		}
	}
}

func stateOf(list []server.Machine, id string) string {
	for _, m := range list {
		if m.ID == id {
			return m.State
		}
	}
	return ""
}

// pair starts daemons A (127.0.0.2) and B (127.0.0.3) that list each other.
func pair(t *testing.T) (a, b *running, fakeA, fakeB *tailnettest.Fake) {
	t.Helper()
	port := freePort(t)
	ma, mb := mach("nA", "alpha", "127.0.0.2"), mach("nB", "beta", "127.0.0.3")
	fakeA = &tailnettest.Fake{Users: users(7)}
	fakeA.Set(tailnet.Status{Self: ma, Peers: []tailnet.Machine{mb}}, nil)
	fakeB = &tailnettest.Fake{Users: users(7)}
	fakeB.Set(tailnet.Status{Self: mb, Peers: []tailnet.Machine{ma}}, nil)
	return start(t, fakeA, port, ""), start(t, fakeB, port, ""), fakeA, fakeB
}

const loadOnB = `{"type":"load","title":"Load","inputs":{"host":[{"machine":"nB","node":"computer","port":"host"}]}}`

func TestTwoDaemonsSeeEachOther(t *testing.T) {
	a, b, _, _ := pair(t)
	eventually(t, "A sees B online", func() bool { return stateOf(a.machines(), "nB") == "online" })
	eventually(t, "B sees A online", func() bool { return stateOf(b.machines(), "nA") == "online" })
	list := a.machines()
	if len(list) != 2 || list[0].ID != "nA" || !list[0].Self || list[0].Name != "alpha" {
		t.Fatalf("machines = %+v", list)
	}
}

func TestCrossMachineWrite(t *testing.T) {
	a, b, _, _ := pair(t)
	eventually(t, "A sees B online", func() bool { return stateOf(a.machines(), "nB") == "online" })
	ch := a.events()
	waitEvent(t, ch, "B snapshot", func(e event.Event) bool { return e.Type == "snapshot" && e.Machine == "nB" })
	// Wait for the live stream (see TestCloudflarePeersWorkWithoutTailscale) before writing.
	waitEvent(t, ch, "metrics from B", func(e event.Event) bool { return e.Type == "metrics" && e.Machine == "nB" })
	status, raw := a.do("POST", "/api/v1/m/nB/nodes", loadOnB)
	if status != 201 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	if status, raw = b.do("GET", "/api/v1/local/nodes", ""); strings.Count(string(raw), `"id"`) != 2 {
		t.Fatalf("B nodes: status %d, body %s", status, raw)
	}
	waitEvent(t, ch, "node event from B", func(e event.Event) bool { return e.Type == "node" && e.Machine == "nB" })
}

func TestPeerLoss(t *testing.T) {
	a, b, _, _ := pair(t)
	ch := a.events()
	waitEvent(t, ch, "B snapshot", func(e event.Event) bool { return e.Type == "snapshot" && e.Machine == "nB" })
	b.stop()
	waitEvent(t, ch, "B offline", func(e event.Event) bool {
		var list []server.Machine
		_ = json.Unmarshal(e.Data, &list)
		return e.Type == "machines" && stateOf(list, "nB") == "offline"
	})
	stale := waitEvent(t, a.events(), "stale B snapshot", func(e event.Event) bool { return e.Type == "snapshot" && e.Machine == "nB" })
	if !strings.Contains(string(stale.Data), `"stale":true`) {
		t.Fatalf("snapshot = %s", stale.Data)
	}
	if status, raw := a.do("POST", "/api/v1/m/nB/nodes", loadOnB); status != 502 {
		t.Fatalf("write to an offline peer: status %d, body %s", status, raw)
	}
}

func TestForeignUserRejected(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{Users: users(9)}
	fake.Set(tailnet.Status{Self: mach("nB", "beta", "127.0.0.3")}, nil)
	start(t, fake, port, "")
	var res *http.Response
	eventually(t, "tailnet listener", func() bool {
		var err error
		res, err = http.Get(fmt.Sprintf("http://127.0.0.3:%d/api/v1/local/info", port))
		return err == nil
	})
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != 403 || !strings.Contains(string(raw), `"identity"`) {
		t.Fatalf("status = %d, body = %s", res.StatusCode, raw)
	}
}

func TestTailnetListenerIgnoresToken(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{Users: users(9)}
	fake.Set(tailnet.Status{Self: mach("nB", "beta", "127.0.0.3")}, nil)
	r := start(t, fake, port, "")
	var status int
	eventually(t, "tailnet listener", func() bool {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.3:%d/api/v1/machines", port), nil)
		req.Header.Set("Authorization", "Bearer "+r.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		res.Body.Close()
		status = res.StatusCode
		return true
	})
	if status != 403 {
		t.Fatalf("the loopback token was accepted on the tailnet listener: status %d", status)
	}
}

func TestLoopbackNeedsToken(t *testing.T) {
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	r := start(t, fake, freePort(t), "")
	res, err := http.Get(r.url + "/api/v1/machines")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

func TestStartsWithoutTailscaleUsingCache(t *testing.T) {
	dir := t.TempDir()
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	first := start(t, fake, freePort(t), dir)
	if status, raw := first.do("POST", "/api/v1/m/nA/nodes", strings.ReplaceAll(loadOnB, "nB", "nA")); status != 201 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	first.stop()

	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	second := start(t, fake, freePort(t), dir)
	if _, raw := second.do("GET", "/api/v1/local/nodes", ""); strings.Count(string(raw), `"id"`) != 2 {
		t.Fatalf("saved nodes not served: %s", raw)
	}
	if list := second.machines(); len(list) != 1 || list[0].ID != "nA" || !list[0].Self {
		t.Fatalf("machines = %+v", list)
	}
}

func TestWaitsForFirstIdentity(t *testing.T) {
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	r := launch(t, fake, freePort(t), "")
	select {
	case <-r.ready:
		t.Fatal("ready before Tailscale gave an identity")
	case err := <-r.err:
		t.Fatalf("daemon exited instead of waiting: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	select {
	case <-r.ready:
	case <-time.After(time.Second):
		t.Fatal("not ready after Tailscale came up")
	}
}

func TestTailnetListenerFollowsIP(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	start(t, fake, port, "")
	get := func(ip string) bool {
		res, err := http.Get(fmt.Sprintf("http://%s:%d/api/v1/local/info", ip, port))
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == 200
	}
	eventually(t, "listener on the first address", func() bool { return get("127.0.0.2") })
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.4")}, nil)
	eventually(t, "listener on the new address", func() bool { return get("127.0.0.4") })
	if get("127.0.0.2") {
		t.Fatal("the old address is still served")
	}
}

func TestPortInUse(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	err = Run(context.Background(), Options{DataDir: t.TempDir(), Port: freePort(t), LoopbackAddr: held.Addr().String(), Source: fake, Web: web})
	if err == nil || !strings.Contains(err.Error(), "already running or port") {
		t.Fatalf("err = %v", err)
	}
}

func TestServesIndex(t *testing.T) {
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	r := start(t, fake, freePort(t), "")
	for _, path := range []string{"/", "/some/route"} {
		status, raw := r.do("GET", path, "")
		if status != 200 || string(raw) != "<html>canvas</html>" {
			t.Fatalf("%s: status %d, body %q", path, status, raw)
		}
	}
	if status, raw := r.do("GET", "/assets/app.js", ""); status != 200 || string(raw) != "console.log(1)" {
		t.Fatalf("asset: status %d, body %q", status, raw)
	}
	if status, _ := r.do("GET", "/assets/missing.js", ""); status != 404 {
		t.Fatalf("a missing asset must be 404, not the index page: status %d", status)
	}
}

func TestTokenExchangeOpensCanvas(t *testing.T) {
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	r := start(t, fake, freePort(t), "")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(r.url + "/?token=" + r.token)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 303 || len(res.Cookies()) != 1 {
		t.Fatalf("status = %d, cookies = %v", res.StatusCode, res.Cookies())
	}
}

func TestOwnTailnetAddressIsNotABypass(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	start(t, fake, port, "")
	// Connect from the daemon's own address, as another account on this computer could.
	local := &http.Client{Transport: &http.Transport{DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}}).DialContext}}
	var status int
	eventually(t, "tailnet listener", func() bool {
		res, err := local.Get(fmt.Sprintf("http://127.0.0.2:%d/api/v1/local/nodes", port))
		if err != nil {
			return false
		}
		res.Body.Close()
		status = res.StatusCode
		return true
	})
	if status != 403 {
		t.Fatalf("a local caller reached the API without the token: status %d", status)
	}
}

func TestFirstStartServesWaitingPageThenCanvas(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{}
	fake.Set(tailnet.Status{}, errors.New("please sign in"))
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{DataDir: dir, Port: port, Source: fake, Retry: fast, Web: web}) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	var token string
	eventually(t, "waiting listener", func() bool {
		raw, _ := os.ReadFile(filepath.Join(dir, "token"))
		token = string(raw)
		req, _ := http.NewRequest("GET", base+"/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode == 503 && strings.Contains(string(body), "Waiting for Tailscale") && strings.Contains(string(body), "please sign in")
	})
	res, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("unauthenticated waiting page: %d", res.StatusCode)
	}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	eventually(t, "real handler on same listener", func() bool {
		req, _ := http.NewRequest("GET", base+"/api/v1/local/info", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		return res.StatusCode == 200
	})
}

func TestTailnetEventsFollowAvailability(t *testing.T) {
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	r := start(t, fake, freePort(t), "")
	ch := r.events()
	waitEvent(t, ch, "tailnet available", func(e event.Event) bool {
		return e.Type == "tailnet" && strings.Contains(string(e.Data), `"available":true`)
	})
	fake.Set(tailnet.Status{}, errors.New("signed out"))
	waitEvent(t, ch, "tailnet unavailable", func(e event.Event) bool {
		return e.Type == "tailnet" && strings.Contains(string(e.Data), `"available":false`) && strings.Contains(string(e.Data), "signed out")
	})
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	waitEvent(t, ch, "tailnet recovers", func(e event.Event) bool {
		return e.Type == "tailnet" && strings.Contains(string(e.Data), `"available":true`)
	})
}

func TestContinueWithoutTailscaleStartsCanvas(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{}
	fake.Set(tailnet.Status{}, errors.New("not signed in"))
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{DataDir: dir, Port: port, Source: fake, Retry: fast, Web: web}) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	var token string
	eventually(t, "waiting page", func() bool {
		raw, _ := os.ReadFile(filepath.Join(dir, "token"))
		token = string(raw)
		req, _ := http.NewRequest("GET", base+"/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode == 503 && strings.Contains(string(body), "/api/v1/local/standalone")
	})

	// Unauthenticated POST must be rejected.
	res, err := http.Post(base+"/api/v1/local/standalone", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("unauthenticated standalone POST: %d", res.StatusCode)
	}

	// Authenticated POST generates a local identity and starts the canvas.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest("POST", base+"/api/v1/local/standalone", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 303 {
		t.Fatalf("standalone POST status = %d", res.StatusCode)
	}

	eventually(t, "canvas ready after standalone POST", func() bool {
		req, _ := http.NewRequest("GET", base+"/api/v1/local/info", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		return res.StatusCode == 200
	})
}
