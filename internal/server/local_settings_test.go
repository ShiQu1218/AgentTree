package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/cloudflare"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

func localAuthServer(t *testing.T, mode auth.Mode, dir string) *httptest.Server {
	t.Helper()
	h := New(Options{
		DataDir: dir,
		Info:    func() Info { return Info{ID: self, Name: "alpha"} },
	})
	api := auth.Middleware(auth.Config{
		Mode:     mode,
		Token:    "secret",
		Hosts:    func() []string { return []string{"local.test"} },
		Source:   &tailnet.Fake{Users: map[string]int64{"127.0.0.1": 7}},
		SelfUser: func() int64 { return 7 },
		Peer:     func(string) (string, bool) { return "peer", true },
	})(h)
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv
}

func TestLocalBrowseLoopbackOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode   auth.Mode
		status int
	}{
		{auth.Loopback, 200},
		{auth.Tailnet, 403},
		{auth.Cloudflare, 403},
	} {
		srv := localAuthServer(t, tc.mode, dir)
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/local/browse", strings.NewReader(`{"path":`+mustJSON(t, dir)+`}`))
		req.Host = "local.test"
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Cf-Access-Jwt-Assertion", "tok")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Errorf("mode %v: status = %d, want %d", tc.mode, res.StatusCode, tc.status)
		}
	}
}

func TestCloudflareSettingsLoopbackOnlyAndRedactsSecret(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		mode   auth.Mode
		method string
		status int
	}{
		{auth.Tailnet, "GET", 403},
		{auth.Tailnet, "PUT", 403},
		{auth.Cloudflare, "GET", 403},
		{auth.Cloudflare, "PUT", 403},
	} {
		srv := localAuthServer(t, tc.mode, dir)
		req, _ := http.NewRequest(tc.method, srv.URL+"/api/v1/local/cloudflare", strings.NewReader(`{"enabled":false}`))
		req.Host = "local.test"
		req.Header.Set("Cf-Access-Jwt-Assertion", "tok")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Errorf("mode %v %s: status = %d, want %d", tc.mode, tc.method, res.StatusCode, tc.status)
		}
	}

	srv := localAuthServer(t, auth.Loopback, dir)
	do := func(method, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+"/api/v1/local/cloudflare", strings.NewReader(body))
		req.Host = "local.test"
		req.Header.Set("Authorization", "Bearer secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var buf strings.Builder
		_, _ = buf.WriteString("")
		raw := make([]byte, 8192)
		n, _ := res.Body.Read(raw)
		return res.StatusCode, string(raw[:n])
	}

	status, body := do("GET", "")
	if status != 200 || !strings.Contains(body, `"machine":"`+self+`"`) || !strings.Contains(body, `"configured":false`) {
		t.Fatalf("initial GET: %d %s", status, body)
	}

	payload := `{"enabled":true,"config":{"teamDomain":"team.cloudflareaccess.com","audience":"aud-1","hostname":"pc1.example.com","clientId":"id-1","clientSecret":"top-secret-1","withoutTailscale":true,"peers":[{"machine":"m2","name":"pc2","hostname":"pc2.example.com","clientId":"id-2"}]}}`
	status, body = do("PUT", payload)
	if status != 200 || strings.Contains(body, "top-secret-1") || !strings.Contains(body, `"secretSet":true`) || !strings.Contains(body, `"configured":true`) {
		t.Fatalf("PUT failed or leaked secret: %d %s", status, body)
	}

	// Updating peers without re-sending clientSecret preserves the stored secret.
	updatePayload := `{"enabled":true,"config":{"teamDomain":"team.cloudflareaccess.com","audience":"aud-1","hostname":"pc1.example.com","clientId":"id-1","clientSecret":"","withoutTailscale":false,"peers":[]}}`
	status, body = do("PUT", updatePayload)
	if status != 200 || strings.Contains(body, "top-secret-1") || !strings.Contains(body, `"secretSet":true`) {
		t.Fatalf("PUT preserve secret: %d %s", status, body)
	}
	loaded, err := cloudflare.Load(dir)
	if err != nil || loaded == nil || loaded.ClientSecret != "top-secret-1" || loaded.WithoutTailscale {
		t.Fatalf("loaded = %+v, err = %v", loaded, err)
	}

	// Disabling removes cloudflare.json.
	status, body = do("PUT", `{"enabled":false}`)
	if status != 200 || !strings.Contains(body, `"configured":false`) {
		t.Fatalf("disable PUT: %d %s", status, body)
	}
	if _, err := os.Stat(filepath.Join(dir, cloudflare.FileName)); !os.IsNotExist(err) {
		t.Fatalf("cloudflare.json still exists: %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
