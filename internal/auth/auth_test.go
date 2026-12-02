package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

const token = "t0k"

var ok = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

func loopback() http.Handler {
	return Middleware(Config{Mode: Loopback, Hosts: func() []string { return []string{"127.0.0.1:7717"} }, Token: token})(ok)
}

func tailnetHandler(f *tailnettest.Fake) http.Handler {
	return Middleware(Config{
		Mode: Tailnet, Hosts: func() []string { return []string{"100.64.0.1:7717"} },
		Source: f, SelfUser: func() int64 { return 7 }, SelfIP: func() string { return "100.64.0.1" },
	})(ok)
}

type opt func(*http.Request)

func do(h http.Handler, method, target string, opts ...opt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = "127.0.0.1:7717"
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func cookie(r *http.Request) { r.AddCookie(&http.Cookie{Name: CookieName, Value: token}) }
func host(h string) opt      { return func(r *http.Request) { r.Host = h } }
func header(k, v string) opt { return func(r *http.Request) { r.Header.Set(k, v) } }
func remote(addr string) opt {
	return func(r *http.Request) { r.RemoteAddr = addr; r.Host = "100.64.0.1:7717" }
}
func code(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Error struct{ Code string } }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body.Error.Code
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, errCode string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d (body %q)", w.Code, status, w.Body.String())
	}
	if errCode != "" && code(t, w) != errCode {
		t.Fatalf("code = %q, want %q", code(t, w), errCode)
	}
}

func TestLoopbackNoToken(t *testing.T) {
	expect(t, do(loopback(), "GET", "/api/x"), 401, "token")
}

func TestLoopbackCookie(t *testing.T) {
	expect(t, do(loopback(), "GET", "/api/x", cookie), 200, "")
}

func TestLoopbackWrongCookie(t *testing.T) {
	w := do(loopback(), "GET", "/api/x", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: CookieName, Value: "bad"}) })
	expect(t, w, 401, "token")
}

func TestLoopbackBearer(t *testing.T) {
	expect(t, do(loopback(), "GET", "/api/x", header("Authorization", "Bearer "+token)), 200, "")
}

func TestLoopbackEmptyTokenNeverMatches(t *testing.T) {
	h := Middleware(Config{Mode: Loopback, Hosts: func() []string { return []string{"127.0.0.1:7717"} }, Token: ""})(ok)
	expect(t, do(h, "GET", "/api/x", header("Authorization", "Bearer ")), 401, "token")
}

func TestLoopbackTokenExchange(t *testing.T) {
	w := do(loopback(), "GET", "/?token="+token)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("status = %d, location = %q", w.Code, w.Header().Get("Location"))
	}
	set := w.Header().Get("Set-Cookie")
	for _, want := range []string{CookieName + "=" + token, "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(set, want) {
			t.Fatalf("Set-Cookie %q lacks %q", set, want)
		}
	}
}

func TestLoopbackWrongExchange(t *testing.T) {
	w := do(loopback(), "GET", "/?token=bad")
	expect(t, w, 401, "token")
	if w.Header().Get("Set-Cookie") != "" {
		t.Fatal("a wrong token must not set a cookie")
	}
}

func TestHostRejected(t *testing.T) {
	expect(t, do(loopback(), "GET", "/api/x", cookie, host("evil.example:7717")), 403, "host")
}

func TestOriginRejected(t *testing.T) {
	expect(t, do(loopback(), "POST", "/api/x", cookie, header("Origin", "http://evil.example")), 403, "origin")
}

func TestOriginSameHostAllowed(t *testing.T) {
	expect(t, do(loopback(), "POST", "/api/x", cookie, header("Origin", "http://127.0.0.1:7717")), 200, "")
}

func TestNoOriginAllowed(t *testing.T) {
	expect(t, do(loopback(), "POST", "/api/x", cookie), 200, "")
}

func TestCrossSiteFetchRejected(t *testing.T) {
	// A browser marks a request made by another site even when it omits Origin.
	expect(t, do(loopback(), "POST", "/api/x", cookie, header("Sec-Fetch-Site", "cross-site")), 403, "origin")
}

func fake() *tailnettest.Fake {
	return &tailnettest.Fake{Users: map[string]int64{"100.64.0.2": 7, "100.64.0.9": 9}}
}

func TestTailnetSameUser(t *testing.T) {
	expect(t, do(tailnetHandler(fake()), "GET", "/api/x", remote("100.64.0.2:5000")), 200, "")
}

func TestTailnetForeignUser(t *testing.T) {
	expect(t, do(tailnetHandler(fake()), "GET", "/api/x", remote("100.64.0.9:5000")), 403, "identity")
}

func TestTailnetUnknownIP(t *testing.T) {
	expect(t, do(tailnetHandler(fake()), "GET", "/api/x", remote("100.64.0.50:5000")), 403, "identity")
}

func TestTailnetTokenDoesNotBypassIdentity(t *testing.T) {
	w := do(tailnetHandler(fake()), "GET", "/api/x", remote("100.64.0.9:5000"), cookie, header("Authorization", "Bearer "+token))
	expect(t, w, 403, "identity")
}

func TestTailnetHostRejected(t *testing.T) {
	w := do(tailnetHandler(fake()), "GET", "/api/x", remote("100.64.0.2:5000"), host("evil.example:7717"))
	expect(t, w, 403, "host")
}

func TestTailnetCachesWhoIs(t *testing.T) {
	f := fake()
	h := tailnetHandler(f)
	do(h, "GET", "/api/x", remote("100.64.0.2:5000"))
	do(h, "GET", "/api/x", remote("100.64.0.2:6000"))
	if f.Calls() != 1 {
		t.Fatalf("WhoIs calls = %d, want 1", f.Calls())
	}
}

func TestTailnetCachesFailuresBriefly(t *testing.T) {
	f := &tailnettest.Fake{Users: map[string]int64{}}
	h := tailnetHandler(f)
	expect(t, do(h, "GET", "/api/x", remote("100.64.0.2:5000")), 403, "identity")
	f.SetUsers(map[string]int64{"100.64.0.2": 7})
	// A burst right after a failure must not start one tailscale process per request.
	expect(t, do(h, "GET", "/api/x", remote("100.64.0.2:5000")), 403, "identity")
	if f.Calls() != 1 {
		t.Fatalf("WhoIs calls = %d, want 1", f.Calls())
	}
}

func TestTailnetRetriesFailureAfterShortWait(t *testing.T) {
	old := whoIsFailureTTL
	whoIsFailureTTL = 10 * time.Millisecond
	t.Cleanup(func() { whoIsFailureTTL = old })
	f := &tailnettest.Fake{Users: map[string]int64{}}
	h := tailnetHandler(f)
	expect(t, do(h, "GET", "/api/x", remote("100.64.0.2:5000")), 403, "identity")
	f.SetUsers(map[string]int64{"100.64.0.2": 7})
	time.Sleep(20 * time.Millisecond)
	expect(t, do(h, "GET", "/api/x", remote("100.64.0.2:5000")), 200, "")
}

// slowSource answers WhoIs only after release closes and counts the calls.
type slowSource struct {
	tailnettest.Fake
	release chan struct{}
	calls   atomic.Int32
}

func (s *slowSource) WhoIs(context.Context, string) (int64, error) {
	s.calls.Add(1)
	<-s.release
	return 7, nil
}

func TestTailnetCoalescesConcurrentWhoIs(t *testing.T) {
	src := &slowSource{release: make(chan struct{})}
	h := Middleware(Config{
		Mode: Tailnet, Hosts: func() []string { return []string{"100.64.0.1:7717"} },
		Source: src, SelfUser: func() int64 { return 7 }, SelfIP: func() string { return "100.64.0.1" },
	})(ok)
	const requests = 50
	codes := make(chan int, requests)
	var wg sync.WaitGroup
	for range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- do(h, "GET", "/api/x", remote("100.64.0.2:5000")).Code
		}()
	}
	for src.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // let the other requests reach the lookup
	close(src.release)
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
	}
	if n := src.calls.Load(); n != 1 {
		t.Fatalf("WhoIs calls = %d, want 1", n)
	}
}

func TestLoadOrCreateToken(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateToken(dir)
	if err != nil || len(first) != 64 {
		t.Fatalf("token = %q, err = %v", first, err)
	}
	second, err := LoadOrCreateToken(dir)
	if err != nil || second != first {
		t.Fatalf("second = %q, err = %v", second, err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(dir, "token"))
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v", info.Mode().Perm())
		}
	}
}

func TestLoadOrCreateTokenReplacesShortFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadOrCreateToken(dir)
	if err != nil || len(got) != 64 {
		t.Fatalf("token = %q, err = %v", got, err)
	}
}

func TestTailnetRejectsOwnAddress(t *testing.T) {
	// Any local account can connect to this machine's own Tailscale address, and
	// Tailscale reports such a caller as this user. Only the loopback token proves who it is.
	f := &tailnettest.Fake{Users: map[string]int64{"100.64.0.1": 7}}
	expect(t, do(tailnetHandler(f), "GET", "/api/x", remote("100.64.0.1:5000")), 403, "identity")
	if f.Calls() != 0 {
		t.Fatal("the caller must be rejected before Tailscale is asked")
	}
}

func cloudflareHandler() http.Handler {
	return Middleware(Config{
		Mode: Cloudflare, Hosts: func() []string { return []string{"a.example.com"} },
		Peer: func(token string) (string, bool) { return "nB", token == "signed" },
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		machine, viaCloudflare := CloudflarePeer(r)
		if machine != "nB" || !viaCloudflare || IsLoopback(r) || r.Header.Get(accessTokenHeader) != "" || r.Header.Get("Cookie") != "" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
}

func TestCloudflareAcceptsOnlyAVerifiedPeer(t *testing.T) {
	h, public := cloudflareHandler(), host("a.example.com")
	expect(t, do(h, "GET", "/api/x", public, header(accessTokenHeader, "signed"), header("Cookie", "CF_Authorization=signed")), 200, "")
	expect(t, do(h, "POST", "/api/x", public, header(accessTokenHeader, "signed")), 200, "")
	expect(t, do(h, "GET", "/api/x", public), 403, "identity")
	expect(t, do(h, "GET", "/api/x", public, header(accessTokenHeader, "forged")), 403, "identity")
	// A local program reaching the listener directly has the loopback token at most.
	expect(t, do(h, "GET", "/api/x", public, header("Authorization", "Bearer "+token), cookie), 403, "identity")
	expect(t, do(h, "GET", "/api/x", header(accessTokenHeader, "signed")), 403, "host")
	expect(t, do(h, "POST", "/api/x", public, header(accessTokenHeader, "signed"), header("Origin", "https://a.example.com")), 403, "origin")
	twice := func(r *http.Request) {
		r.Header.Add(accessTokenHeader, "forged")
		r.Header.Add(accessTokenHeader, "signed")
	}
	expect(t, do(h, "GET", "/api/x", public, twice), 403, "identity")
}

func TestCloudflareWithoutAVerifierRefusesEveryone(t *testing.T) {
	h := Middleware(Config{Mode: Cloudflare, Hosts: func() []string { return []string{"a.example.com"} }})(ok)
	expect(t, do(h, "GET", "/api/x", host("a.example.com"), header(accessTokenHeader, "signed")), 403, "identity")
}

func TestCloudflarePeerIsEmptyOnOtherListeners(t *testing.T) {
	h := Middleware(Config{Mode: Loopback, Hosts: func() []string { return []string{"127.0.0.1:7717"} }, Token: token})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if machine, viaCloudflare := CloudflarePeer(r); machine != "" || viaCloudflare {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	expect(t, do(h, "GET", "/api/x", cookie, header(accessTokenHeader, "signed")), 200, "")
}
