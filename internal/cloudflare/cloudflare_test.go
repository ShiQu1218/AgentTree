package cloudflare

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/cloudflare/cftest"
)

const aud = "aud-self"

func config(transport http.RoundTripper) Config {
	return Config{
		TeamDomain: cftest.Team, Audience: aud, Hostname: "a.example.com", ClientID: "a.access", ClientSecret: "secret-a", Transport: transport,
		Peers: []Peer{{Machine: "nB", Hostname: "b.example.com", ClientID: "b.access"}},
	}
}

func link(t *testing.T, transport http.RoundTripper) *Link {
	t.Helper()
	l, err := New(config(transport))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCallerAcceptsOnlyAListedPeersValidToken(t *testing.T) {
	fake := cftest.New()
	other, err := rsa.GenerateKey(rand.Reader, minKeyBits)
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{"aud": []string{aud}, "iss": "https://" + cftest.Team, "exp": time.Now().Unix() + 300, "common_name": "b.access", "sub": ""}
	set := func(k string, v any) func(map[string]any) { return func(c map[string]any) { c[k] = v } }
	valid := fake.Token("b.access", aud, nil)
	parts := strings.Split(valid, ".")
	longer := strings.Split(fake.Token("b.access", aud, set("exp", time.Now().Unix()+9999)), ".")
	cases := []struct{ name, token, want string }{
		{"valid", valid, "nB"},
		{"audience as a string", fake.Token("b.access", aud, set("aud", aud)), "nB"},
		{"empty", "", ""},
		{"not a token", "abc", ""},
		{"unlisted service token", fake.Token("c.access", aud, nil), ""},
		{"own service token", fake.Token("a.access", aud, nil), ""},
		{"another application", fake.Token("b.access", "aud-other", nil), ""},
		{"another team", fake.Token("b.access", aud, set("iss", "https://evil.cloudflareaccess.com")), ""},
		{"expired", fake.Token("b.access", aud, set("exp", time.Now().Unix()-1)), ""},
		{"no expiry", fake.Token("b.access", aud, func(c map[string]any) { delete(c, "exp") }), ""},
		{"not valid yet", fake.Token("b.access", aud, set("nbf", time.Now().Unix()+3600)), ""},
		{"a signed-in person", fake.Token("b.access", aud, set("sub", "user-1")), ""},
		{"signed by another key", cftest.Sign(other, map[string]any{"alg": "RS256", "kid": "fake"}, claims), ""},
		{"unknown key ID", cftest.Sign(fake.Key, map[string]any{"alg": "RS256", "kid": "other"}, claims), ""},
		{"unsigned", cftest.Sign(fake.Key, map[string]any{"alg": "none", "kid": "fake"}, claims), ""},
		{"symmetric algorithm", cftest.Sign(fake.Key, map[string]any{"alg": "HS256", "kid": "fake"}, claims), ""},
		{"signature removed", parts[0] + "." + parts[1] + ".", ""},
		{"claims swapped after signing", parts[0] + "." + longer[1] + "." + parts[2], ""},
		{"oversized", valid + strings.Repeat("A", maxTokenBytes), ""},
	}
	l := link(t, fake)
	for _, tc := range cases {
		got, ok := l.Caller(tc.token)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: got %q, %v", tc.name, got, ok)
		}
	}
}

func TestKeysAreDownloadedOnceAndUnknownIDsAreRateLimited(t *testing.T) {
	fake := cftest.New()
	l := link(t, fake)
	now := time.Now()
	l.verifier.now = func() time.Time { return now }
	unknown := cftest.Sign(fake.Key, map[string]any{"alg": "RS256", "kid": "other"}, map[string]any{})
	for range 5 {
		if _, ok := l.Caller(fake.Token("b.access", aud, nil)); !ok {
			t.Fatal("valid token refused")
		}
		l.Caller(unknown)
	}
	if fake.Calls != 1 {
		t.Fatalf("keys downloaded %d times, want 1", fake.Calls)
	}
	now = now.Add(keysRetry + time.Second)
	l.Caller(unknown)
	now = now.Add(keysTTL + time.Second)
	l.Caller(fake.Token("b.access", aud, func(c map[string]any) { c["exp"] = now.Unix() + 300 }))
	if fake.Calls != 3 {
		t.Fatalf("keys downloaded %d times, want 3", fake.Calls)
	}
}

func TestAFailedKeyDownloadRefusesTheToken(t *testing.T) {
	fake := cftest.New()
	l := link(t, roundTripper(func(r *http.Request) (*http.Response, error) { return reply(r, http.StatusBadGateway, nil), nil }))
	if _, ok := l.Caller(fake.Token("b.access", aud, nil)); ok {
		t.Fatal("a token was accepted without signing keys")
	}
}

func TestWeakKeysAreRefused(t *testing.T) {
	weak, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	fake := cftest.New()
	fake.Key = weak
	l := link(t, fake)
	if _, ok := l.Caller(fake.Token("b.access", aud, nil)); ok {
		t.Fatal("a token signed by a 1024-bit key was accepted")
	}
}

func TestRoundTripSendsTheSecretOnlyToListedPeers(t *testing.T) {
	var last *http.Request
	l := link(t, roundTripper(func(r *http.Request) (*http.Response, error) {
		last = r
		return reply(r, http.StatusOK, nil), nil
	}))
	for _, target := range []string{"http://b.example.com/x", "https://evil.example.com/x", "https://b.example.com.evil.example/x", "https://a.example.com/x", "https://b.example.com:8443/x"} {
		req, _ := http.NewRequest("GET", target, nil)
		if _, err := l.RoundTrip(req); err == nil {
			t.Errorf("%s: sent", target)
		}
	}
	if last != nil {
		t.Fatal("a refused request reached the network")
	}
	req, _ := http.NewRequest("GET", "https://b.example.com/x", nil)
	req.Header.Set(TokenHeader, "smuggled")
	req.Header.Set("Cookie", "CF_Authorization=smuggled")
	if _, err := l.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	got := last.Header
	if got.Get(clientIDHeader) != "a.access" || got.Get(clientSecretHeader) != "secret-a" || got.Get(TokenHeader) != "" || got.Get("Cookie") != "" {
		t.Fatalf("headers sent: %v", got)
	}
	if req.Header.Get(clientSecretHeader) != "" {
		t.Fatal("the caller's request was changed")
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	followed := 0
	l := link(t, roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/start" {
			followed++
		}
		res := reply(r, http.StatusFound, nil)
		res.Header.Set("Location", "https://b.example.com/login")
		return res, nil
	}))
	res, err := l.Client().Get("https://b.example.com/start")
	if err != nil || res.StatusCode != http.StatusFound || followed != 0 {
		t.Fatalf("status %v, err %v, followed %d", res, err, followed)
	}
}

func TestFakeCarriesAServiceTokenRequestToTheOrigin(t *testing.T) {
	fake := cftest.New()
	b, err := New(Config{TeamDomain: cftest.Team, Audience: "aud-b", Hostname: "b.example.com", ClientID: "b.access", ClientSecret: "secret-b", Transport: fake,
		Peers: []Peer{{Machine: "nA", Hostname: "a.example.com", ClientID: "a.access"}}})
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		machine, _ := b.Caller(r.Header.Get(TokenHeader))
		_, _ = w.Write([]byte(r.Host + " " + machine + " " + r.Header.Get(clientSecretHeader)))
	}))
	defer origin.Close()
	fake.Serve("b.example.com", "aud-b", origin.Listener.Addr().String())
	a := link(t, fake)
	res, err := a.Client().Get("https://b.example.com/")
	if err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("an unissued service token got %v, %v", res, err)
	}
	fake.Issue("a.access", "secret-a")
	res, err = a.Client().Get("https://b.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if string(body) != "b.example.com nA " {
		t.Fatalf("origin saw %q", body)
	}
}

func TestLoad(t *testing.T) {
	valid := `{"teamDomain":"Team.cloudflareaccess.com","audience":"abc","hostname":"A.Example.com","clientId":"a.access","clientSecret":"s","peers":[{"machine":"nB","hostname":"b.example.com","clientId":"b.access"}]}`
	write := func(body string, mode os.FileMode) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	if c, err := Load(t.TempDir()); c != nil || err != nil {
		t.Fatalf("missing file: %v, %v", c, err)
	}
	c, err := Load(write(valid, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if c.TeamDomain != "team.cloudflareaccess.com" || c.Hostname != "a.example.com" || c.Listen != DefaultListen || c.Peers[0].Name != "b.example.com" {
		t.Fatalf("defaults: %+v", c)
	}
	if runtime.GOOS != "windows" {
		if _, err := Load(write(valid, 0o644)); err == nil {
			t.Fatal("a secret file readable by others was accepted")
		}
	}
	bad := map[string]string{
		"unknown field":       strings.Replace(valid, `"audience"`, `"extra":1,"audience"`, 1),
		"team elsewhere":      strings.Replace(valid, "Team.cloudflareaccess.com", "team.cloudflareaccess.com.evil.example", 1),
		"team with a path":    strings.Replace(valid, "Team.cloudflareaccess.com", "team.cloudflareaccess.com/x", 1),
		"hostname with a URL": strings.Replace(valid, "A.Example.com", "https://a.example.com", 1),
		"hostname with port":  strings.Replace(valid, "A.Example.com", "a.example.com:443", 1),
		"no secret":           strings.Replace(valid, `"clientSecret":"s"`, `"clientSecret":""`, 1),
		"secret with newline": strings.Replace(valid, `"clientSecret":"s"`, `"clientSecret":"s\nX: y"`, 1),
		"public listener":     strings.Replace(valid, `"audience"`, `"listen":"0.0.0.0:7718","audience"`, 1),
		"lan listener":        strings.Replace(valid, `"audience"`, `"listen":"192.168.1.5:7718","audience"`, 1),
		"named listener":      strings.Replace(valid, `"audience"`, `"listen":"localhost:7718","audience"`, 1),
		"shared token":        strings.Replace(valid, `"clientId":"b.access"`, `"clientId":"a.access"`, 1),
		"own hostname":        strings.Replace(valid, `"hostname":"b.example.com"`, `"hostname":"a.example.com"`, 1),
		"peer without ID":     strings.Replace(valid, `"machine":"nB"`, `"machine":""`, 1),
		"repeated peer":       strings.Replace(valid, `"peers":[`, `"peers":[{"machine":"nB","hostname":"c.example.com","clientId":"c.access"},`, 1),
	}
	for name, body := range bad {
		if _, err := Load(write(body, 0o600)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Save writes the client secret, so it must stay private, atomic and validated.
func TestSaveAndRemove(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	cfg := config(nil)
	if err := Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Peers[0].Name != "" {
		t.Fatal("Save changed the caller's peers")
	}
	path := filepath.Join(dir, FileName)
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("saved file: %v %v", info, err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ClientSecret != "secret-a" || loaded.Hostname != "a.example.com" || loaded.Peers[0].Name != "b.example.com" {
		t.Fatalf("round trip: %+v", loaded)
	}

	invalid := config(nil)
	invalid.Listen = "0.0.0.0:7718"
	if err := Save(dir, invalid); err == nil {
		t.Fatal("a public listener was saved")
	}
	if kept, err := Load(dir); err != nil || kept.Listen != DefaultListen {
		t.Fatalf("a refused save changed the file: %+v %v", kept, err)
	}

	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(dir); c != nil || err != nil {
		t.Fatalf("after Remove: %v %v", c, err)
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("removing twice: %v", err)
	}
}

func reply(r *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}
}
