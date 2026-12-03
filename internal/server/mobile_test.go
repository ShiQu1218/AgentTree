package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/install"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

const mobileHost = "alpha.tail.ts.net:7700"

// mobileServer serves the canvas the way a daemon does on one listener. A
// browser at 127.0.0.1 is Tailscale user browserUser; this computer is user 7.
func mobileServer(t *testing.T, mode auth.Mode, browserUser int64) *httptest.Server {
	t.Helper()
	tools, err := access.New(t.TempDir(), self)
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{
		Info:   func() Info { return Info{ID: self, Name: "alpha", DNSName: "alpha.tail.ts.net"} },
		Access: tools,
		Web: fstest.MapFS{
			"index.html":           {Data: []byte("<!doctype html><title>AgentTree</title>")},
			"manifest.webmanifest": {Data: []byte(`{"name":"AgentTree"}`)},
		},
		DataDir:      t.TempDir(),
		Elevation:    func() install.ElevationStatus { return install.ElevationStatus{Supported: true} },
		SetElevation: func(bool) error { t.Error("a remote request changed elevated mode"); return nil },
		MobileURL:    func() string { return "http://" + mobileHost + "/" },
	})
	srv := httptest.NewServer(auth.Middleware(auth.Config{
		Mode:     mode,
		Token:    "secret",
		Hosts:    func() []string { return []string{mobileHost} },
		Source:   &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": browserUser}},
		SelfUser: func() int64 { return 7 },
	})(h))
	t.Cleanup(srv.Close)
	return srv
}

// browserDo sends a same-origin browser request; a loopback one carries the canvas cookie.
func browserDo(t *testing.T, srv *httptest.Server, method, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = mobileHost
	req.Header.Set("Origin", "http://"+mobileHost)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "secret"})
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestTailnetBrowserLoadsCanvas(t *testing.T) {
	srv := mobileServer(t, auth.Tailnet, 7)
	for _, tc := range []struct{ path, contentType string }{
		{"/", "text/html"},
		{"/some/canvas/route", "text/html"},
		{"/manifest.webmanifest", "application/manifest+json"},
		{"/api/v1/machines", "application/json"},
	} {
		res := browserDo(t, srv, "GET", tc.path, "")
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), tc.contentType) {
			t.Errorf("GET %s = %d %q, want 200 %s", tc.path, res.StatusCode, res.Header.Get("Content-Type"), tc.contentType)
		}
	}
}

func TestTailnetBrowserOfAnotherUserIsRefused(t *testing.T) {
	srv := mobileServer(t, auth.Tailnet, 8)
	for _, p := range []string{"/", "/manifest.webmanifest", "/api/v1/local/info"} {
		if res := browserDo(t, srv, "GET", p, ""); res.StatusCode != 403 {
			t.Errorf("GET %s = %d, want 403", p, res.StatusCode)
		}
	}
}

func TestLocalInfoReportsViewer(t *testing.T) {
	for _, tc := range []struct {
		mode      auth.Mode
		loopback  bool
		mobileURL string
	}{
		{auth.Loopback, true, "http://" + mobileHost + "/"},
		// A remote browser learns nothing about where this computer can be reached.
		{auth.Tailnet, false, ""},
	} {
		res := browserDo(t, mobileServer(t, tc.mode, 7), "GET", "/api/v1/local/info", "")
		var got struct {
			ID        string `json:"id"`
			Loopback  bool   `json:"loopback"`
			MobileURL string `json:"mobileUrl"`
		}
		if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.ID != self || got.Loopback != tc.loopback || got.MobileURL != tc.mobileURL {
			t.Errorf("mode %v: info = %+v", tc.mode, got)
		}
	}
}

// A phone on the tailnet controls nodes but never this computer's host-local settings.
func TestTailnetBrowserCannotChangeHostSettings(t *testing.T) {
	srv := mobileServer(t, auth.Tailnet, 7)
	settings := `{"allowAccess":"on","folders":[],"allowRemotePluginInstall":true}`
	for _, tc := range []struct{ method, path, body string }{
		{"PATCH", "/api/v1/local/access/settings", settings},
		{"PATCH", "/api/v1/m/" + self + "/access/settings", settings},
		{"PATCH", "/api/v1/local/screen/settings", `{"allowScreenView":true,"allowScreenControl":true}`},
		{"GET", "/api/v1/local/screen/settings", ""},
		{"POST", "/api/v1/local/elevation", `{"enabled":true}`},
		{"GET", "/api/v1/local/elevation", ""},
		{"PUT", "/api/v1/local/cloudflare", `{"enabled":false}`},
		{"POST", "/api/v1/local/browse", `{"path":"/"}`},
		{"POST", "/api/v1/m/" + self + "/plugins", `{"url":"https://example.com/p.git","commit":"0123456789abcdef0123456789abcdef01234567"}`},
		{"DELETE", "/api/v1/m/" + self + "/plugins/demo", ""},
	} {
		if res := browserDo(t, srv, tc.method, tc.path, tc.body); res.StatusCode != 403 {
			t.Errorf("%s %s = %d, want 403", tc.method, tc.path, res.StatusCode)
		}
	}
	// The settings are unchanged, and the same requests work on the loopback canvas.
	local := mobileServer(t, auth.Loopback, 7)
	if res := browserDo(t, local, "PATCH", "/api/v1/local/access/settings", settings); res.StatusCode != 200 {
		t.Errorf("loopback PATCH access settings = %d, want 200", res.StatusCode)
	}
}

// A page on another site cannot drive the canvas through a phone's browser.
func TestTailnetBrowserCrossSiteRefused(t *testing.T) {
	srv := mobileServer(t, auth.Tailnet, 7)
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/m/"+self+"/nodes", strings.NewReader(`{}`))
	req.Host = mobileHost
	req.Header.Set("Origin", "http://evil.test")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("cross-site POST = %d, want 403", res.StatusCode)
	}
}
