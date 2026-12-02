package llmapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

const waitLong = 10 * time.Second

// seen is one request as a mock LLM received it.
type seen struct {
	method, path, auth, contentType string
	contentLength                   int64
	body                            []byte
	header                          http.Header
}

// mockLLM records every request and answers with JSON plus the given headers.
func mockLLM(t *testing.T, header http.Header) (*httptest.Server, chan seen) {
	t.Helper()
	got := make(chan seen, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- seen{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.ContentLength, body, r.Header.Clone()}
		for k, vs := range header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(proxyTransport.CloseIdleConnections)
	return srv, got
}

func next(t *testing.T, ch chan seen) seen {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(waitLong):
		t.Fatal("the mock LLM got no request")
		return seen{}
	}
}

func none(t *testing.T, ch chan seen) {
	t.Helper()
	select {
	case s := <-ch:
		t.Fatalf("the mock LLM got an unexpected request: %s %s", s.method, s.path)
	default:
	}
}

// startNode resolves an enabled node on an ephemeral loopback port; it returns the base URL and key.
func startNode(t *testing.T, m *Manager, id string, fields map[string]any, llms ...resolve.Input) (string, string) {
	t.Helper()
	f := map[string]any{"enabled": true, "access": "local", "port": 0}
	maps.Copy(f, fields)
	res, err := m.Resolve(context.Background(), apiRequest(apiNode(id, f), llms...))
	if err != nil || res.Status.State != resolve.StateOK {
		t.Fatalf("resolve: %v %+v", err, res.Status)
	}
	m.mu.Lock()
	port := m.instances[id].port
	m.mu.Unlock()
	key, err := m.keys.Ensure(id)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), key
}

type reqOpt func(*http.Request)

func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }
func withHost(h string) reqOpt      { return func(r *http.Request) { r.Host = h } }

func send(t *testing.T, method, url, key string, body io.Reader, opts ...reqOpt) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res, out
}

// openAIError checks the OpenAI error envelope.
func openAIError(t *testing.T, res *http.Response, body []byte, status int) {
	t.Helper()
	if res.StatusCode != status {
		t.Fatalf("status = %d, want %d: %s", res.StatusCode, status, body)
	}
	var e struct {
		Error struct{ Message, Type, Code string }
	}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") || json.Unmarshal(body, &e) != nil || e.Error.Message == "" || e.Error.Type == "" || e.Error.Code == "" {
		t.Fatalf("not an OpenAI error (%s): %s", res.Header.Get("Content-Type"), body)
	}
}

func chat(model string) io.Reader {
	return strings.NewReader(`{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`)
}

var (
	refA = graph.Ref{Machine: "m1", Node: "aaaaaa1111111111", Port: "llm"}
	refB = graph.Ref{Machine: "m1", Node: "bbbbbb2222222222", Port: "llm"}
)

func TestProxyHostAllowlistAndCORS(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, http.Header{"Access-Control-Allow-Origin": {"https://evil.example"}, "Set-Cookie": {"s=1"}})
	in := online(refA, llm.URL+"/v1", "qwen")
	base, key := startNode(t, m, "n1", nil, in)

	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"), withHost("evil.attacker.com"))
	openAIError(t, res, body, http.StatusForbidden)
	none(t, got)

	preflight := func() *http.Response {
		res, _ := send(t, http.MethodOptions, base+"/v1/chat/completions", "", nil,
			withHeader("Origin", "https://app.example"), withHeader("Access-Control-Request-Method", "POST"), withHeader("Access-Control-Request-Headers", "authorization, content-type"))
		return res
	}
	// With CORS off a preflight gets 204 without CORS headers and is never charged to the
	// wrong-key limiter.
	for i := 0; i < authFailLimit+5; i++ {
		if res := preflight(); res.StatusCode != http.StatusNoContent || res.Header.Get("Access-Control-Allow-Origin") != "" || res.Header.Get("Access-Control-Allow-Headers") != "" {
			t.Fatalf("preflight with CORS off = %d %v", res.StatusCode, res.Header)
		}
	}
	if res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default")); res.StatusCode != http.StatusOK {
		t.Fatalf("after preflights = %d %s", res.StatusCode, body)
	}
	next(t, got)
	if res, _ := send(t, http.MethodOptions, base+"/v1/chat/completions", "", nil, withHost("evil.attacker.com")); res.StatusCode != http.StatusForbidden {
		t.Fatalf("preflight with forged Host = %d", res.StatusCode)
	}

	startNode(t, m, "n1", map[string]any{"allowCors": true}, in)
	res = preflight()
	if res.StatusCode != http.StatusNoContent || res.Header.Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(strings.ToLower(res.Header.Get("Access-Control-Allow-Headers")), "authorization") {
		t.Fatalf("preflight = %d %v", res.StatusCode, res.Header)
	}
	none(t, got)

	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"), withHeader("Origin", "https://app.example"))
	if res.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("chat = %d %s", res.StatusCode, body)
	}
	if v := res.Header.Values("Access-Control-Allow-Origin"); len(v) != 1 || v[0] != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q", v)
	}
	if res.Header.Get("Set-Cookie") != "" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("response headers = %v", res.Header)
	}
	next(t, got)
}

func TestProxyAuthRateLimitAndProxyClientIP(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, nil)
	base, key := startNode(t, m, "n1", map[string]any{"access": "cloudflare"}, online(refA, llm.URL+"/v1", "qwen"))
	url := base + "/v1/chat/completions"

	res, body := send(t, http.MethodPost, url, "", chat("default"), withHeader("CF-Connecting-IP", "192.0.2.1"))
	openAIError(t, res, body, http.StatusUnauthorized)
	res, body = send(t, http.MethodPost, url, "wrong", chat("default"), withHeader("CF-Connecting-IP", "192.0.2.1"))
	openAIError(t, res, body, http.StatusUnauthorized)

	attacker := withHeader("CF-Connecting-IP", "203.0.113.9")
	for i := 0; i < authFailLimit; i++ {
		res, body := send(t, http.MethodPost, url, "wrong", chat("default"), attacker)
		openAIError(t, res, body, http.StatusUnauthorized)
	}
	res, body = send(t, http.MethodPost, url, "wrong", chat("default"), attacker)
	openAIError(t, res, body, http.StatusTooManyRequests)
	res, body = send(t, http.MethodPost, url, key, chat("default"), attacker)
	openAIError(t, res, body, http.StatusTooManyRequests)
	none(t, got)

	// Another client behind the same local cloudflared is not locked out.
	identity := map[string]string{
		"CF-Connecting-IP": "198.51.100.7", "Cf-Ray": "abc", "Cf-Ipcountry": "TW",
		"Tailscale-User-Login": "alice@example.com", "Tailscale-User-Name": "Alice", "Tailscale-User-Profile-Pic": "https://x/p.png",
		"Forwarded": "for=198.51.100.7", "X-Forwarded-For": "198.51.100.7", "X-Forwarded-Host": "llm.example.com", "X-Forwarded-Proto": "https", "X-Real-Ip": "198.51.100.7",
	}
	opts := []reqOpt{withHeader("X-Kept", "yes")}
	for k, v := range identity {
		opts = append(opts, withHeader(k, v))
	}
	res, body = send(t, http.MethodPost, url, key, chat("default"), opts...)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("other client = %d %s", res.StatusCode, body)
	}
	s := next(t, got)
	if s.auth != "" {
		t.Fatalf("upstream received Authorization %q", s.auth)
	}
	for k := range identity {
		if v := s.header.Get(k); v != "" {
			t.Errorf("upstream received %s: %q", k, v)
		}
	}
	if s.header.Get("X-Kept") != "yes" {
		t.Error("ordinary headers must still reach the LLM")
	}
}

func TestClientKeyTrustsProxyHeadersOnlyFromLoopback(t *testing.T) {
	req := func(remote string, h map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.RemoteAddr = remote
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	cf := map[string]string{"CF-Connecting-IP": "203.0.113.9"}
	ts := map[string]string{"Tailscale-User-Login": "alice@example.com", "X-Forwarded-For": "100.64.0.1, 100.64.0.2"}
	xff := map[string]string{"X-Forwarded-For": "100.64.0.1, 100.64.0.2"}
	owner := map[string]string{}
	viaCaddy := map[string]string{"X-Forwarded-For": "198.51.100.7"}
	forged := map[string]string{"X-Forwarded-For": "198.51.100.7", "Tailscale-User-Login": "alice@example.com"}
	for _, c := range []struct {
		remote string
		h      map[string]string
		want   string
	}{
		{"127.0.0.1:5000", cf, "127.0.0.1|CF-Connecting-IP=203.0.113.9"},
		{"[::1]:5000", cf, "::1|CF-Connecting-IP=203.0.113.9"},
		{"127.0.0.1:5000", nil, "127.0.0.1"},
		{"192.0.2.5:5000", cf, "192.0.2.5"},
		{"127.0.0.1:5000", ts, "127.0.0.1|Tailscale-User-Login=alice@example.com|X-Forwarded-For=100.64.0.2"},
		{"127.0.0.1:5000", xff, "127.0.0.1|X-Forwarded-For=100.64.0.2"},
		{"100.64.0.9:5000", ts, "100.64.0.9"},
		{"127.0.0.1:5000", owner, "127.0.0.1"},
		{"127.0.0.1:5000", viaCaddy, "127.0.0.1|X-Forwarded-For=198.51.100.7"},
		{"127.0.0.1:5000", forged, "127.0.0.1|Tailscale-User-Login=alice@example.com|X-Forwarded-For=198.51.100.7"},
	} {
		if got := clientKey(req(c.remote, c.h)); got != c.want {
			t.Errorf("clientKey(%s, %v) = %q, want %q", c.remote, c.h, got, c.want)
		}
	}
}

func TestAuthLimiterIsBounded(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newAuthLimiter(func() time.Time { return now })
	for i := 0; i < authLimiterMax+50; i++ {
		l.fail(fmt.Sprint(i))
	}
	if n := l.size(); n > authLimiterMax {
		t.Fatalf("tracked %d keys", n)
	}
	for i := 0; i < authFailLimit; i++ {
		l.fail("x")
	}
	if !l.blocked("x") {
		t.Fatal("x must be blocked")
	}
	now = now.Add(authFailWindow)
	if l.blocked("x") {
		t.Fatal("the block must end after the window")
	}
}

func TestProxyPathTraversalMethodAndSSRF(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, nil)
	base, key := startNode(t, m, "n1", nil,
		online(refA, llm.URL+"/v1", "good"),
		online(refB, "http://169.254.169.254/latest", "metadata"),
		online(graph.Ref{Machine: "m3", Node: "cccccc3333333333", Port: "llm"}, "http://127.0.0.1:7717/api/v1/local/nodes", "control"),
	)
	for _, p := range []string{"/v1/%2e%2e/api/delete", "/v1/../admin", "/v1/%252e%252e/admin"} {
		res, body := send(t, http.MethodPost, base+p, key, chat("good"))
		openAIError(t, res, body, http.StatusBadRequest)
	}
	res, body := send(t, http.MethodPost, base+"/v1/unknown-endpoint", key, chat("good"))
	openAIError(t, res, body, http.StatusNotFound)
	res, body = send(t, http.MethodGet, base+"/v1/chat/completions", key, nil)
	openAIError(t, res, body, http.StatusMethodNotAllowed)
	if res.Header.Get("Allow") == "" {
		t.Fatal("405 without Allow")
	}
	for _, model := range []string{"metadata", "control"} {
		res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat(model))
		openAIError(t, res, body, http.StatusServiceUnavailable)
	}
	none(t, got)

	for raw, ok := range map[string]bool{
		"http://127.0.0.1:1234/v1":                                    true,
		"http://localhost:1234/v1/":                                   true,
		"http://127.0.0.1:7717/t/0123456789abcdef0123456789abcdef/v1": true,
		"http://169.254.169.254/latest":                               false,
		"http://127.0.0.1:7717/api/v1/local/nodes":                    false,
		"http://127.0.0.1:7717//api/v1/local/nodes":                   false,
		"http://127.0.0.1:7717/api/v1/local":                          false,
		"https://127.0.0.1:1234/v1":                                   false,
	} {
		if got := validAPIBase(raw, false, 0) != nil; got != ok {
			t.Errorf("validAPIBase(%q) = %v, want %v", raw, got, ok)
		}
	}
}

func TestReservedDefaultModelID(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, nil)
	base, key := startNode(t, m, "n1", nil, online(refA, llm.URL+"/v1", "default"))
	m.mu.Lock()
	id := m.instances["n1"].wires[refA].exposedID
	m.mu.Unlock()
	if id != "default@aaaaaa" {
		t.Fatalf("exposed ID = %q", id)
	}
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat(id))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("chat = %d %s", res.StatusCode, body)
	}
	if s := next(t, got); !strings.Contains(string(s.body), `"model":"default"`) {
		t.Fatalf("upstream body = %s", s.body)
	}
}

func TestProxyModelsDefaultHotSwapContentLengthAndMultipart(t *testing.T) {
	m := newTestManager(t, "", "")
	llmA, gotA := mockLLM(t, nil)
	llmB, gotB := mockLLM(t, nil)
	const long = "qwen2.5-coder-32b-instruct"
	a, b := online(refA, llmA.URL+"/v1/", long), online(refB, llmB.URL+"/v1", "llama")
	base, key := startNode(t, m, "n1", nil, a, b)

	res, body := send(t, http.MethodGet, base+"/v1/models", key, nil)
	var list struct {
		Object string
		Data   []struct{ ID, Object string }
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(body, &list) != nil || list.Object != "list" {
		t.Fatalf("models = %d %s", res.StatusCode, body)
	}
	ids := []string{}
	for _, d := range list.Data {
		ids = append(ids, d.ID)
	}
	if strings.Join(ids, ",") != "default,"+long+",llama" {
		t.Fatalf("model IDs = %v", ids)
	}
	for _, id := range []string{"default", "llama"} {
		res, body := send(t, http.MethodGet, base+"/v1/models/"+id, key, nil)
		var one struct{ ID, Object string }
		if res.StatusCode != http.StatusOK || json.Unmarshal(body, &one) != nil || one.ID != id || one.Object != "model" {
			t.Fatalf("model %s = %d %s", id, res.StatusCode, body)
		}
	}
	res, body = send(t, http.MethodGet, base+"/v1/models/nope", key, nil)
	openAIError(t, res, body, http.StatusNotFound)

	// "default" is rewritten to the longer real name, with a matching Content-Length;
	// the trailing slash of apiBase does not double up.
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, strings.NewReader(`{"model":"default","temperature":0.2}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("chat = %d %s", res.StatusCode, body)
	}
	s := next(t, gotA)
	var sent map[string]any
	if s.path != "/v1/chat/completions" || json.Unmarshal(s.body, &sent) != nil || sent["model"] != long || sent["temperature"] != 0.2 || s.contentLength != int64(len(s.body)) {
		t.Fatalf("upstream got %s %s (len %d) %s", s.method, s.path, s.contentLength, s.body)
	}

	// Unknown model names are refused, not silently rerouted.
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("gpt-4"))
	openAIError(t, res, body, http.StatusNotFound)
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, strings.NewReader(`[1,2]`))
	openAIError(t, res, body, http.StatusBadRequest)

	// Changing defaultModel moves "default".
	startNode(t, m, "n1", map[string]any{"defaultModel": "llama"}, a, b)
	send(t, http.MethodPost, base+"/v1/embeddings", key, strings.NewReader(`{"model":"default","input":"x"}`))
	if s := next(t, gotB); s.path != "/v1/embeddings" || !strings.Contains(string(s.body), `"model":"llama"`) {
		t.Fatalf("B got %s %s", s.path, s.body)
	}
	// Rewiring B away moves "default" back; an explicit default that is offline answers 503.
	startNode(t, m, "n1", map[string]any{"defaultModel": "llama"}, a, offline(refB))
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"))
	openAIError(t, res, body, http.StatusServiceUnavailable)
	startNode(t, m, "n1", nil, a)
	send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"))
	next(t, gotA)
	none(t, gotB)

	// Multipart audio streams to the default backend untouched.
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("model", "whisper-1")
	fw, _ := mw.CreateFormFile("file", "a.wav")
	_, _ = fw.Write([]byte("RIFF-audio"))
	_ = mw.Close()
	raw := form.String()
	res, body = send(t, http.MethodPost, base+"/v1/audio/transcriptions", key, &form, withHeader("Content-Type", mw.FormDataContentType()))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("audio = %d %s", res.StatusCode, body)
	}
	if s := next(t, gotA); s.path != "/v1/audio/transcriptions" || string(s.body) != raw || !strings.HasPrefix(s.contentType, "multipart/form-data") {
		t.Fatalf("audio upstream got %s %q", s.path, s.contentType)
	}

	// A JSON route reads any non-multipart body as JSON (curl -d sends form-urlencoded).
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"), withHeader("Content-Type", "application/x-www-form-urlencoded"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("form-urlencoded JSON = %d %s", res.StatusCode, body)
	}
	if s := next(t, gotA); s.contentType != "application/json" || !strings.Contains(string(s.body), `"messages"`) {
		t.Fatalf("upstream got %q %s", s.contentType, s.body)
	}
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, strings.NewReader("not json"), withHeader("Content-Type", "text/plain"))
	openAIError(t, res, body, http.StatusBadRequest)
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, strings.NewReader("--x--"), withHeader("Content-Type", "multipart/form-data; boundary=x"))
	openAIError(t, res, body, http.StatusUnsupportedMediaType)
	none(t, gotA)

	// Oversized JSON is refused whole.
	big := `{"model":"default","x":"` + strings.Repeat("a", maxJSONBody) + `"}`
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, strings.NewReader(big))
	openAIError(t, res, body, http.StatusRequestEntityTooLarge)
	none(t, gotA)
}

// slowSSE streams one chunk per receive on step and reports when its request context ends.
func slowSSE(t *testing.T) (*httptest.Server, chan struct{}, chan struct{}) {
	t.Helper()
	step, done := make(chan struct{}), make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { done <- struct{}{} }()
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; ; i++ {
			fmt.Fprintf(w, "data: chunk-%d\n\n", i)
			w.(http.Flusher).Flush()
			select {
			case <-step:
			case <-r.Context().Done():
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(proxyTransport.CloseIdleConnections)
	return srv, step, done
}

func TestProxyMidStreamCancellationOnUnwireAndRegenerate(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, step, done := slowSSE(t)
	in := online(refA, llm.URL+"/v1", "slow")
	base, key := startNode(t, m, "n1", nil, in)

	stream := func(key string) (*http.Response, *bufio.Reader) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(`{"model":"default","stream":true}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("stream = %d", res.StatusCode)
		}
		return res, bufio.NewReader(res.Body)
	}
	readChunk := func(r *bufio.Reader, want string) {
		t.Helper()
		line := make(chan string, 1)
		go func() { s, _ := r.ReadString('\n'); _, _ = r.ReadString('\n'); line <- s }()
		select {
		case s := <-line:
			if strings.TrimSpace(s) != "data: "+want {
				t.Fatalf("chunk = %q, want %q", s, want)
			}
		case <-time.After(waitLong):
			t.Fatalf("chunk %s was buffered", want)
		}
	}
	ended := func(r *bufio.Reader) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(waitLong):
			t.Fatal("upstream request was not cancelled")
		}
		eof := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, r); close(eof) }()
		select {
		case <-eof:
		case <-time.After(waitLong):
			t.Fatal("client stream did not end")
		}
	}

	// Unwire mid-stream.
	res, r := stream(key)
	if res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal("missing X-Accel-Buffering: no")
	}
	readChunk(r, "chunk-0")
	step <- struct{}{}
	readChunk(r, "chunk-1")
	startNode(t, m, "n1", nil)
	ended(r)

	// Regenerate mid-stream.
	startNode(t, m, "n1", nil, in)
	_, r = stream(key)
	readChunk(r, "chunk-0")
	if _, err := m.Call(authContext(t, auth.Loopback), apiNode("n1", nil), "regenerate", nil); err != nil {
		t.Fatal(err)
	}
	ended(r)
	res2, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"))
	openAIError(t, res2, body, http.StatusUnauthorized)
}

// A peer's offer reaches this machine as raw JSON, so a remote wire may only point at this
// daemon's /t/ consumer route, never at another loopback service (R5).
func TestRemoteWireOnlyThroughTunnelRoute(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, nil)
	const hexID = "0123456789abcdef0123456789abcdef"
	plain := graph.Ref{Machine: "m9", Node: "dddddd4444444444", Port: "llm"}
	tunnelled := graph.Ref{Machine: "m9", Node: "eeeeee5555555555", Port: "llm"}
	base, key := startNode(t, m, "n1", nil,
		online(plain, llm.URL+"/v1", "sneaky"),
		online(tunnelled, llm.URL+"/t/"+hexID+"/v1", "remote"),
	)
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("sneaky"))
	openAIError(t, res, body, http.StatusServiceUnavailable)
	none(t, got)
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("remote"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("tunnelled = %d %s", res.StatusCode, body)
	}
	if s := next(t, got); s.path != "/t/"+hexID+"/v1/chat/completions" {
		t.Fatalf("upstream path = %s", s.path)
	}

	for raw, ok := range map[string]bool{
		"http://127.0.0.1:7717/t/" + hexID:                          true,
		"http://127.0.0.1:7717/t/" + hexID + "/v1":                  true,
		"http://127.0.0.1:1234/v1":                                  false,
		"http://127.0.0.1:7717/t/" + strings.ToUpper(hexID) + "/v1": false,
		"http://127.0.0.1:7717/t/" + hexID[:31] + "/v1":             false,
		"http://127.0.0.1:7717/t/" + hexID + "x/v1":                 false,
		"http://127.0.0.1:7717//t/" + hexID + "/v1":                 false,
		"http://127.0.0.1:7717/x/t/" + hexID + "/v1":                false,
	} {
		if got := validAPIBase(raw, true, 0) != nil; got != ok {
			t.Errorf("validAPIBase(%q, remote) = %v, want %v", raw, got, ok)
		}
	}
}

// With the daemon's loopback port set, a remote wire's /t/ route must name that port; a /t/
// path on any other loopback service is refused (R6).
func TestRemoteWirePinnedToTunnelPort(t *testing.T) {
	m := newTestManager(t, "", "")
	llm, got := mockLLM(t, nil)
	const hexID = "0123456789abcdef0123456789abcdef"
	_, llmPortStr, _ := net.SplitHostPort(strings.TrimPrefix(llm.URL, "http://"))
	llmPort, _ := strconv.Atoi(llmPortStr)
	m.SetTunnelPort(llmPort + 1) // the mock LLM is not the daemon's tunnel route
	remote := graph.Ref{Machine: "m9", Node: "eeeeee5555555555", Port: "llm"}
	base, key := startNode(t, m, "n1", nil, online(remote, llm.URL+"/t/"+hexID+"/v1", "remote"))
	res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("remote"))
	openAIError(t, res, body, http.StatusServiceUnavailable)
	none(t, got)

	m.SetTunnelPort(llmPort)
	base, key = startNode(t, m, "n1", nil, online(remote, llm.URL+"/t/"+hexID+"/v1", "remote"))
	res, body = send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("remote"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("pinned port = %d %s", res.StatusCode, body)
	}
	next(t, got)

	for raw, ok := range map[string]bool{
		"http://127.0.0.1:7717/t/" + hexID + "/v1": true,
		"http://localhost:7717/t/" + hexID + "/v1": true,
		"http://127.0.0.1:7718/t/" + hexID + "/v1": false,
		"http://127.0.0.1/t/" + hexID + "/v1":      false,
	} {
		if got := validAPIBase(raw, true, 7717) != nil; got != ok {
			t.Errorf("validAPIBase(%q, remote, 7717) = %v, want %v", raw, got, ok)
		}
	}
	if validAPIBase("http://127.0.0.1:1234/v1", false, 7717) == nil {
		t.Error("a local wire is not pinned to the tunnel port")
	}
}

// fixedLLM answers every request with the given status, Content-Type and body.
func fixedLLM(t *testing.T, status int, contentType, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(proxyTransport.CloseIdleConnections)
	return srv
}

func TestProxyRewritesNonJSONUpstreamErrors(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		contentType string
		body        string
		rewritten   bool
	}{
		{"cloudflare 502 page", http.StatusBadGateway, "text/html; charset=UTF-8", "<!DOCTYPE html><title>502: Bad gateway</title>", true},
		{"gateway timeout page", http.StatusGatewayTimeout, "text/html", "<html>504</html>", true},
		{"cloudflare 524 page", 524, "text/html", "<html>A timeout occurred</html>", true},
		{"plain text error", http.StatusInternalServerError, "text/plain", "boom", true},
		{"no content type", http.StatusServiceUnavailable, "", "busy", true},
		{"json error kept", http.StatusBadRequest, "application/json; charset=utf-8", `{"error":{"message":"bad","type":"x","code":"y"}}`, false},
		{"json 502 kept as 503", http.StatusBadGateway, "application/json", `{"error":{"message":"model crashed","type":"x","code":"y"}}`, false},
		{"json 504 kept as 503", http.StatusGatewayTimeout, "application/json", `{"error":{"message":"slow","type":"x","code":"y"}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t, "", "")
			llm := fixedLLM(t, tc.status, tc.contentType, tc.body)
			base, key := startNode(t, m, "n1", nil, online(refA, llm.URL+"/v1", "m"))
			res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"))
			want := tc.status
			if want == http.StatusBadGateway || want == http.StatusGatewayTimeout || want == 524 {
				want = http.StatusServiceUnavailable // Cloudflare would hide a 502/504 body
			}
			openAIError(t, res, body, want)
			if tc.rewritten && strings.Contains(string(body), "<") {
				t.Fatalf("HTML leaked to the client: %s", body)
			}
			if !tc.rewritten && string(body) != tc.body {
				t.Fatalf("JSON error body changed: %s", body)
			}
			if tc.rewritten && res.Header.Get("Content-Length") != strconv.Itoa(len(body)) {
				t.Fatalf("Content-Length = %q, body %d bytes", res.Header.Get("Content-Length"), len(body))
			}
		})
	}
}

func TestProxyLabelsEventStreamsUTF8(t *testing.T) {
	const event = "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"繁體中文 🧋\"}}]}\n\n"
	for _, ct := range []string{"text/event-stream", "text/event-stream; charset=utf-8"} {
		m := newTestManager(t, "", "")
		llm := fixedLLM(t, http.StatusOK, ct, event)
		base, key := startNode(t, m, "n1", nil, online(refA, llm.URL+"/v1", "m"))
		res, body := send(t, http.MethodPost, base+"/v1/chat/completions", key, chat("default"))
		if got := res.Header.Get("Content-Type"); got != "text/event-stream; charset=utf-8" {
			t.Fatalf("Content-Type = %q for upstream %q", got, ct)
		}
		if string(body) != event { // the stream itself passes through byte for byte
			t.Fatalf("body = %q", body)
		}
	}
}
