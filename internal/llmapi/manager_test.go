package llmapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
	"github.com/ShiQu1218/AgentTree/internal/testport"
)

var testReserved = []int{7717, 7718}

func newTestManager(t *testing.T, tailIP, tailDNS string) *Manager {
	t.Helper()
	m, err := New(context.Background(), t.TempDir(), testReserved, func() string { return tailIP }, func() string { return tailDNS })
	if err != nil {
		t.Fatal(err)
	}
	m.allowEphemeralPort = true
	m.self = "m1" // what Register sets to the daemon's machine ID
	t.Cleanup(m.Shutdown)
	return m
}

func apiNode(id string, fields map[string]any) graph.Node {
	return graph.Node{ID: id, Type: "llm-api", Title: "LLM API", Fields: fields}
}

func apiRequest(n graph.Node, llms ...resolve.Input) resolve.Request {
	return resolve.Request{Node: n, Type: graph.Builtins()["llm-api"], Inputs: map[string][]resolve.Input{"llm": llms}}
}

func online(ref graph.Ref, apiBase, model string) resolve.Input {
	raw, _ := json.Marshal(map[string]string{"apiBase": apiBase, "model": model})
	return resolve.Input{Ref: ref, Offer: raw}
}

func offline(ref graph.Ref) resolve.Input { return resolve.Input{Ref: ref, Offline: true} }

// authContext returns a request context produced by the real auth middleware (ruling R1).
func authContext(t *testing.T, mode auth.Mode) context.Context {
	t.Helper()
	got := make(chan context.Context, 1)
	srv := httptest.NewServer(auth.Middleware(auth.Config{
		Mode:     mode,
		Token:    "secret",
		Hosts:    func() []string { return []string{"local.test"} },
		Source:   &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": 7}},
		SelfUser: func() int64 { return 7 },
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got <- r.Context() })))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/local/nodes", nil)
	req.Host = "local.test"
	req.Header.Set("Authorization", "Bearer secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	select {
	case ctx := <-got:
		return ctx
	default:
		t.Fatalf("auth middleware refused the request: %d", res.StatusCode)
		return nil
	}
}

func info(t *testing.T, m *Manager, ctx context.Context, n graph.Node) NodeInfo {
	t.Helper()
	raw, err := m.Call(ctx, n, "info", nil)
	if err != nil {
		t.Fatal(err)
	}
	var ni NodeInfo
	if err := json.Unmarshal(raw, &ni); err != nil {
		t.Fatal(err)
	}
	return ni
}

func TestNormalizePublicURL(t *testing.T) {
	good := map[string]string{
		"":                             "",
		"https://llm.example.com":      "https://llm.example.com/v1",
		"https://llm.example.com/":     "https://llm.example.com/v1",
		"https://llm.example.com/v1":   "https://llm.example.com/v1",
		"https://llm.example.com/v1//": "https://llm.example.com/v1",
		"HTTPS://LLM.example.com/api":  "https://llm.example.com/api/v1",
		"http://box.tail1.ts.net:8443": "http://box.tail1.ts.net:8443/v1",
	}
	for in, want := range good {
		got, err := normalizePublicURL(in)
		if err != nil || got != want {
			t.Errorf("normalizePublicURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"javascript:alert(1)", "ftp://x", "https://user:pw@x.example", "https://x.example/?a=1", "https://x.example/#f", "https:///v1", "https://", "x.example"} {
		if got, err := normalizePublicURL(in); err == nil {
			t.Errorf("normalizePublicURL(%q) = %q, want error", in, got)
		}
	}
}

func TestVirtualNICFilterAndDefaultRouteOrder(t *testing.T) {
	nics := []nicAddr{
		{"vEthernet (WSL)", "172.20.0.1"},
		{"docker0", "172.17.0.1"},
		{"br-123", "172.18.0.1"},
		{"WSL", "172.19.0.1"},
		{"tailscale0", "100.100.1.1"},
		{"eth0", "169.254.1.2"},
		{"eth0", "100.64.1.1"},
		{"eth0", "fe80::1"},
		{"eth1", "10.0.0.9"},
		{"eth0", "10.0.0.5"},
		{"wlan0", "192.168.1.20"},
		{"wlan0", "192.168.1.20"},
		{"eth2", "10.0.0.7"},
	}
	got := filterAndSortLANIPs(nics, "192.168.1.20", "10.0.0.7")
	want := []string{"192.168.1.20", "10.0.0.5", "10.0.0.9"}
	if !slices.Equal(got, want) {
		t.Fatalf("filterAndSortLANIPs = %v, want %v", got, want)
	}
	// A Hyper-V external switch carries the physical NIC's address on a vEthernet adapter.
	nics = append(nics, nicAddr{"vEthernet (External Switch)", "192.168.0.42"})
	got = filterAndSortLANIPs(nics, "192.168.0.42", "10.0.0.7")
	want = []string{"192.168.0.42", "10.0.0.5", "10.0.0.9", "192.168.1.20"}
	if !slices.Equal(got, want) {
		t.Fatalf("filterAndSortLANIPs with vEthernet default = %v, want %v", got, want)
	}
	for _, defaultIP := range []string{"169.254.1.2", "100.100.1.1", "127.0.0.1"} {
		if got := filterAndSortLANIPs([]nicAddr{{"vEthernet", defaultIP}}, defaultIP, ""); len(got) != 0 {
			t.Errorf("default %s kept: %v", defaultIP, got)
		}
	}
	for name, virtual := range map[string]bool{"vEthernet (Default Switch)": true, "docker0": true, "br-abc": true, "virbr0": true, "vboxnet0": true, "vmnet8": true, "utun3": true, "Tailscale": true, "zt5u4": true, "eth0": false, "Wi-Fi": false, "Ethernet 2": false, "en0": false} {
		if isVirtualInterface(name) != virtual {
			t.Errorf("isVirtualInterface(%q) = %v", name, !virtual)
		}
	}
}

func TestBuildEndpointsKinds(t *testing.T) {
	kinds := func(eps []Endpoint) []string {
		out := make([]string, len(eps))
		for i, e := range eps {
			if e.Label == "" {
				t.Errorf("endpoint %s has no fallback label", e.URL)
			}
			out[i] = e.Kind
		}
		return out
	}
	eps, _ := buildEndpoints(config{access: accessTailnet, publicURL: "https://llm.example.com/v1"}, 7720, "100.1.2.3", "box.ts.net", nil)
	if got, want := kinds(eps), []string{"local", "tailnetIp", "tailnetDns", "tailscaleServe", "public"}; !slices.Equal(got, want) {
		t.Fatalf("tailnet kinds = %v, want %v", got, want)
	}
	eps, primary := buildEndpoints(config{access: accessLAN}, 7720, "", "", []string{"192.168.1.20", "10.0.0.5"})
	if got, want := kinds(eps), []string{"local", "lan", "lan"}; !slices.Equal(got, want) || primary != "http://192.168.1.20:7720/v1" {
		t.Fatalf("lan kinds = %v (want %v), primary %q", got, want, primary)
	}
}

func TestPortValidationAndReservedPorts(t *testing.T) {
	for _, port := range []any{0.0, 80.0, 70000.0, 7717.0, 7718.0, 7720.5, "7720"} {
		if _, err := parseConfig(map[string]any{"port": port}, testReserved, false); err == nil {
			t.Errorf("port %v accepted", port)
		}
	}
	c, err := parseConfig(map[string]any{}, testReserved, false)
	if err != nil || c.port != 7720 || c.access != "tailnet" || c.enabled || c.allowCors {
		t.Fatalf("defaults = %+v, %v", c, err)
	}
	if c, err = parseConfig(map[string]any{"port": 0.0}, testReserved, true); err != nil || c.port != 0 {
		t.Fatalf("ephemeral port: %+v, %v", c, err)
	}
	if _, err = parseConfig(map[string]any{"access": "internet"}, testReserved, false); err == nil {
		t.Fatal("unknown access accepted")
	}
	if _, err = parseConfig(map[string]any{"publicUrl": "javascript:alert(1)"}, testReserved, false); err == nil {
		t.Fatal("bad publicUrl accepted")
	}
}

func TestDualListenerTailnetAndRollback(t *testing.T) {
	m := newTestManager(t, "127.0.0.2", "box.tail1.ts.net.")
	// Not port 0: the kernel picks it free on 127.0.0.2 only, and may have handed it out on 127.0.0.1.
	n := apiNode("aaaaaaaaaaaaaaaa", map[string]any{"enabled": true, "access": "tailnet", "port": float64(testport.Free(t))})
	res, err := m.Resolve(context.Background(), apiRequest(n))
	if err != nil || res.Status.State != resolve.StateOK {
		t.Fatalf("resolve: %+v, %v", res, err)
	}
	ni := info(t, m, context.Background(), n)
	if !ni.Running || len(ni.ListenAddrs) != 2 || ni.Port == 0 {
		t.Fatalf("info = %+v", ni)
	}
	port := strconv.Itoa(ni.Port)
	want := []string{"127.0.0.2:" + port, "127.0.0.1:" + port}
	if !slices.Equal(ni.ListenAddrs, want) {
		t.Fatalf("listenAddrs = %v, want %v", ni.ListenAddrs, want)
	}
	for _, addr := range want {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("dial %s: %v", addr, err)
		}
		c.Close()
	}
	if ni.PrimaryURL != "http://box.tail1.ts.net:"+port+"/v1" || ni.TailscaleServeCmd != "tailscale serve --bg --https=8443 http://127.0.0.1:"+port {
		t.Fatalf("urls = %q, %q", ni.PrimaryURL, ni.TailscaleServeCmd)
	}

	// The second bind fails: the first listener must be closed again.
	// Not an ephemeral port: the kernel may hand the same number out on 127.0.0.2 to another
	// socket, and the rollback check below would then fail with "address already in use".
	busyPort := testport.Free(t)
	busy, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(busyPort))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	m2 := newTestManager(t, "127.0.0.2", "")
	n2 := apiNode("bbbbbbbbbbbbbbbb", map[string]any{"enabled": true, "access": "tailnet", "port": float64(busyPort)})
	if res, err = m2.Resolve(context.Background(), apiRequest(n2)); err != nil || res.Status.State != resolve.StateError {
		t.Fatalf("conflict resolve: %+v, %v", res, err)
	}
	if ni := info(t, m2, context.Background(), n2); ni.Running || len(ni.ListenAddrs) != 0 || ni.Error == "" {
		t.Fatalf("conflict info = %+v", ni)
	}
	free, err := net.Listen("tcp", "127.0.0.2:"+strconv.Itoa(busyPort))
	if err != nil {
		t.Fatalf("tailnet listener was not rolled back: %v", err)
	}
	free.Close()

	// No tailnet address: an error, and nothing bound.
	m3 := newTestManager(t, "", "")
	if res, err = m3.Resolve(context.Background(), apiRequest(n)); err != nil || res.Status.State != resolve.StateError {
		t.Fatalf("no tailnet ip: %+v, %v", res, err)
	}
}

func TestStableModelDisambiguation(t *testing.T) {
	m := newTestManager(t, "", "")
	n := apiNode("cccccccccccccccc", map[string]any{"enabled": false})
	a := graph.Ref{Machine: "m1", Node: "aaaaaa1111111111", Port: "llm"}
	b := graph.Ref{Machine: "m2", Node: "bbbbbb2222222222", Port: "llm"}
	ids := func() map[graph.Ref]string {
		m.mu.Lock()
		defer m.mu.Unlock()
		out := map[graph.Ref]string{}
		for ref, w := range m.instances[n.ID].wires {
			out[ref] = w.exposedID
		}
		return out
	}
	wire := func(ref graph.Ref) *wiredBackend {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.instances[n.ID].wires[ref]
	}

	if _, err := m.Resolve(context.Background(), apiRequest(n, online(a, "http://127.0.0.1:1/v1", "strata"), online(b, "http://127.0.0.1:2/t/0123456789abcdef0123456789abcdef/v1", "strata"))); err != nil {
		t.Fatal(err)
	}
	if got := ids(); got[a] != "strata" || got[b] != "strata@bbbbbb" {
		t.Fatalf("ids = %v", got)
	}
	aCtx, bCtx := wire(a).ctx, wire(b).ctx

	// A goes offline: its slot and B's ID stay; only A's in-flight requests are cancelled.
	if _, err := m.Resolve(context.Background(), apiRequest(n, offline(a), online(b, "http://127.0.0.1:2/t/0123456789abcdef0123456789abcdef/v1", "strata"))); err != nil {
		t.Fatal(err)
	}
	if got := ids(); got[a] != "strata" || got[b] != "strata@bbbbbb" {
		t.Fatalf("ids after offline = %v", got)
	}
	if aCtx.Err() == nil || bCtx.Err() != nil || wire(b).ctx != bCtx || wire(a).online || !wire(b).online {
		t.Fatal("offline wire must be cancelled and the unchanged wire kept")
	}
	ni := info(t, m, context.Background(), n)
	if len(ni.Models) != 2 || ni.Models[0].Online || !ni.Models[1].Online || !ni.Models[1].Default || ni.Models[0].UpstreamModel != "strata" {
		t.Fatalf("models = %+v", ni.Models)
	}

	// Unwiring B cancels it.
	if _, err := m.Resolve(context.Background(), apiRequest(n, offline(a))); err != nil {
		t.Fatal(err)
	}
	if bCtx.Err() == nil || wire(b) != nil {
		t.Fatal("removed wire must be cancelled")
	}
}

func TestCallInfoAndRegenerateLoopbackRestriction(t *testing.T) {
	m := newTestManager(t, "", "")
	n := apiNode("dddddddddddddddd", map[string]any{"enabled": true, "access": "local", "port": 0.0})
	if res, err := m.Resolve(context.Background(), apiRequest(n)); err != nil || res.Status.State != resolve.StateOK {
		t.Fatalf("resolve: %+v, %v", res, err)
	}
	local, remote := authContext(t, auth.Loopback), authContext(t, auth.Tailnet)
	if !auth.IsLoopbackContext(local) || auth.IsLoopbackContext(remote) {
		t.Fatal("auth contexts are wrong")
	}

	if ni := info(t, m, remote, n); ni.APIKey != "" || !ni.APIKeyRestricted || !ni.Running {
		t.Fatalf("remote info = %+v", ni)
	}
	ni := info(t, m, local, n)
	if ni.APIKey == "" || ni.APIKeyRestricted || ni.PrimaryURL != "http://127.0.0.1:"+strconv.Itoa(ni.Port)+"/v1" {
		t.Fatalf("local info = %+v", ni)
	}
	if !m.keys.Verify(n.ID, ni.APIKey) {
		t.Fatal("info key does not verify")
	}

	if _, err := m.Call(remote, n, "regenerate", nil); err == nil {
		t.Fatal("remote regenerate allowed")
	}
	m.mu.Lock()
	oldKeyCtx := m.instances[n.ID].keyCtx
	m.mu.Unlock()
	raw, err := m.Call(local, n, "regenerate", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		APIKey string `json:"apiKey"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.APIKey == "" || out.APIKey == ni.APIKey {
		t.Fatalf("regenerate = %s, %v", raw, err)
	}
	if m.keys.Verify(n.ID, ni.APIKey) || !m.keys.Verify(n.ID, out.APIKey) {
		t.Fatal("regenerate did not rotate the key")
	}
	m.mu.Lock()
	newKeyCtx := m.instances[n.ID].keyCtx
	m.mu.Unlock()
	if oldKeyCtx.Err() == nil || newKeyCtx.Err() != nil {
		t.Fatal("regenerate must cancel the old key context only")
	}

	if _, err := m.Call(local, n, "nope", nil); !errors.Is(err, resolve.ErrNoCall) {
		t.Fatalf("unknown call: %v", err)
	}

	// Disabled: info still answers, nothing runs.
	n.Fields["enabled"] = false
	if res, err := m.Resolve(context.Background(), apiRequest(n)); err != nil || res.Status.State != resolve.StateOK || res.Status.Message == "" {
		t.Fatalf("disabled resolve: %+v, %v", res, err)
	}
	if ni := info(t, m, local, n); ni.Running || ni.Enabled {
		t.Fatalf("disabled info = %+v", ni)
	}

	m.Remove(n.ID)
	if m.keys.Verify(n.ID, out.APIKey) || newKeyCtx.Err() == nil {
		t.Fatal("remove must delete the key and cancel contexts")
	}
}

func TestHostAllowed(t *testing.T) {
	p := hostPolicy{access: "tailnet", port: 7720, tailnetIP: "100.101.102.103", tailnetDNS: "box.tail1.ts.net", publicHost: "llm.example.com"}
	check := func(p hostPolicy, host string, want bool) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		r.Host = host
		if got, _ := hostAllowed(r, p); got != want {
			t.Errorf("%s host %q = %v, want %v", p.access, host, got, want)
		}
	}
	check(p, "127.0.0.1:7720", true)
	check(p, "LOCALHOST:7720", true)
	check(p, "100.101.102.103:7720", true)
	check(p, "box.tail1.ts.net", true)
	check(p, "box.tail1.ts.net:8443", true)
	check(p, "llm.example.com", true)
	check(p, "100.101.102.103:7721", false)
	check(p, "192.168.1.20:7720", false)
	check(p, "evil.example", false)
	check(p, "127.0.0.1:7721", false)

	p.access = "lan"
	// Any IP literal on the listener's port is safe: DNS rebinding needs a host name.
	check(p, "192.168.1.20:7720", true)
	check(p, "10.1.2.3:7720", true)
	check(p, "[fe80::1]:7720", true)
	check(p, "[2001:db8::5]:7720", true)
	check(p, "100.101.102.103:7720", true)
	check(p, "box.tail1.ts.net", true)
	check(p, "192.168.1.20:7721", false)
	check(p, "192.168.1.20", false)
	check(p, "[2001:db8::5]:7721", false)
	check(p, "evil.example:7720", false)
	check(p, "my-pc.local:7720", false)
	check(p, "llm.example.com", true)

	p.access, p.publicHost = "cloudflare", ""
	check(p, "100.101.102.103:7720", false)
	r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r.Host = "random-words.trycloudflare.com"
	if ok, hint := hostAllowed(r, p); ok || hint == "" {
		t.Fatalf("cloudflare hint = %v, %q", ok, hint)
	}

	p.access, p.publicHost = "local", ""
	check(p, "127.0.0.1:7720", true)
	check(p, "box.tail1.ts.net", false)
}

func TestShutdownWaitsWithoutLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	m, err := New(context.Background(), t.TempDir(), testReserved, func() string { return "" }, func() string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	m.allowEphemeralPort = true
	n := apiNode("eeeeeeeeeeeeeeee", map[string]any{"enabled": true, "access": "local", "port": 0.0})
	if res, err := m.Resolve(context.Background(), apiRequest(n)); err != nil || res.Status.State != resolve.StateOK {
		t.Fatalf("resolve: %+v, %v", res, err)
	}
	addr := info(t, m, context.Background(), n).ListenAddrs[0]
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /v1/models HTTP/1.1\r\nHost: " + addr + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 512)
	if _, err := conn.Read(buf); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() { m.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown hangs")
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("kept-alive connection survived shutdown")
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Fatal("listener survived shutdown")
	}
	conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d before, %d after\n%s", before, after, buf[:runtime.Stack(buf, true)])
	}
	// Resolve after shutdown binds nothing.
	if res, _ := m.Resolve(context.Background(), apiRequest(n)); res.Status.State != resolve.StateError {
		t.Fatalf("resolve after shutdown: %+v", res)
	}
}
