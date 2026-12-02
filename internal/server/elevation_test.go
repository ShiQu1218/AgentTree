package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/install"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

func elevationServer(t *testing.T, mode auth.Mode, status install.ElevationStatus, set func(bool) error) *httptest.Server {
	t.Helper()
	h := New(Options{
		Info:         func() Info { return Info{ID: self, Name: "alpha"} },
		Elevation:    func() install.ElevationStatus { return status },
		SetElevation: set,
	})
	api := auth.Middleware(auth.Config{
		Mode:     mode,
		Token:    "secret",
		Hosts:    func() []string { return []string{"local.test"} },
		Source:   &tailnettest.Fake{Users: map[string]int64{"127.0.0.1": 7}},
		SelfUser: func() int64 { return 7 },
		Peer:     func(string) (string, bool) { return "peer", true },
	})(h)
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv
}

func elevationRequest(t *testing.T, srv *httptest.Server, method, path, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Host = "local.test"
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cf-Access-Jwt-Assertion", "tok")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestElevationOnlyFromLoopback(t *testing.T) {
	for _, mode := range []auth.Mode{auth.Tailnet, auth.Cloudflare} {
		called := false
		srv := elevationServer(t, mode, install.ElevationStatus{Supported: true}, func(bool) error { called = true; return nil })
		for _, method := range []string{"GET", "POST"} {
			if res := elevationRequest(t, srv, method, "/api/v1/local/elevation", `{"enabled":true}`); res.StatusCode != http.StatusForbidden {
				t.Errorf("mode %v %s: status = %d, want 403", mode, method, res.StatusCode)
			}
		}
		// A peer reaching this machine through the /m/ forwarding route must not find it either.
		if res := elevationRequest(t, srv, "POST", "/api/v1/m/"+self+"/elevation", `{"enabled":true}`); res.StatusCode < 400 {
			t.Errorf("mode %v: forwarded route answered %d", mode, res.StatusCode)
		}
		if called {
			t.Fatalf("mode %v: a remote request changed administrator mode", mode)
		}
	}
}

func TestElevationLoopbackReportsAndRequestsChange(t *testing.T) {
	var got []bool
	status := install.ElevationStatus{Supported: true, Enabled: false, Running: false}
	srv := elevationServer(t, auth.Loopback, status, func(on bool) error { got = append(got, on); return nil })

	res := elevationRequest(t, srv, "GET", "/api/v1/local/elevation", "")
	var body install.ElevationStatus
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != 200 || body != status {
		t.Fatalf("GET = %d %+v (%v)", res.StatusCode, body, err)
	}
	if res := elevationRequest(t, srv, "POST", "/api/v1/local/elevation", `{"enabled":true}`); res.StatusCode != http.StatusAccepted {
		t.Fatalf("POST status = %d", res.StatusCode)
	}
	if res := elevationRequest(t, srv, "POST", "/api/v1/local/elevation", `{}`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST without enabled = %d", res.StatusCode)
	}
	if len(got) != 1 || !got[0] {
		t.Fatalf("SetElevation calls = %v", got)
	}
}

func TestElevationUnsupportedRefusesChange(t *testing.T) {
	called := false
	srv := elevationServer(t, auth.Loopback, install.ElevationStatus{}, func(bool) error { called = true; return nil })
	if res := elevationRequest(t, srv, "POST", "/api/v1/local/elevation", `{"enabled":true}`); res.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", res.StatusCode)
	}
	if called {
		t.Fatal("an unsupported computer must not try to elevate")
	}
}
