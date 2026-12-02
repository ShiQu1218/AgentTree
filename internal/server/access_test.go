package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

func TestMCPCapabilityAuthentication(t *testing.T) {
	m, err := access.New(t.TempDir(), self)
	if err != nil {
		t.Fatal(err)
	}
	token, err := m.Grant(access.ConsumerRef{Machine: self, Node: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	h := auth.Middleware(auth.Config{Mode: auth.Loopback, Token: "daemon-secret", Hosts: func() []string { return []string{"local.test"} }})(New(Options{Access: m}))
	for _, tc := range []struct {
		path, host, origin, fetch string
		status                    int
	}{
		{path: "/api/v1/local/mcp/" + token, status: 200},
		{path: "/api/v1/local/mcp/" + token, host: "evil.test", status: 403},
		{path: "/api/v1/local/mcp/" + token, origin: "http://evil.test", status: 403},
		{path: "/api/v1/local/mcp/" + token, fetch: "cross-site", status: 403},
		{path: "/api/v1/local/mcp", status: 404},
		{path: "/api/v1/local/mcp/", status: 404},
		{path: "/api/v1/local/mcp/wrong", status: 404},
		{path: "/api/v1/local/mcp/.", status: 404},
		{path: "/api/v1/local/mcp/..", status: 404},
		{path: "/api/v1/local/info", status: 401},
		{path: "/api/v1/local/access/settings", status: 401},
		{path: "/api/v1/local/access/grants", status: 401},
		{path: "/api/v1/local/plugins", status: 401},
		{path: "/api/v1/local/sessions/agent/ws", status: 401},
		{path: "/api/v1/local/mcp/../access/settings", status: 404},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://local.test"+tc.path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
		if tc.host != "" {
			r.Host = tc.host
		}
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.fetch)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
}

func TestGrantBindsConsumerToCaller(t *testing.T) {
	for _, mode := range []auth.Mode{auth.Loopback, auth.Tailnet} {
		m, err := access.New(t.TempDir(), self)
		if err != nil {
			t.Fatal(err)
		}
		h := auth.Middleware(auth.Config{Mode: mode, Token: "secret", Hosts: func() []string { return []string{"local.test"} }, Source: &tailnettest.Fake{Users: map[string]int64{"100.64.0.2": 7}}, SelfUser: func() int64 { return 7 }})(New(Options{Access: m, Info: func() Info { return Info{ID: self} }, PeerMachine: func(r *http.Request) string {
			if r.RemoteAddr == "100.64.0.2:1234" {
				return "peer"
			}
			return ""
		}}))
		for _, consumer := range []string{self, "peer", "unknown"} {
			for _, path := range []string{"/api/v1/local/access/grants", "/api/v1/m/" + self + "/access/grants"} {
				r := httptest.NewRequest("POST", "http://local.test"+path, strings.NewReader(`{"consumer":{"machine":"`+consumer+`","node":"agent"}}`))
				r.RemoteAddr = "100.64.0.2:1234"
				r.Header.Set("Authorization", "Bearer secret")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				want := 403
				if mode == auth.Loopback && consumer == self || mode == auth.Tailnet && consumer == "peer" {
					want = 200
				}
				if w.Code != want {
					t.Fatalf("mode=%v consumer=%s path=%s: %d %s", mode, consumer, path, w.Code, w.Body.String())
				}
			}
		}
	}
}

// Access settings decide whether peers may run shells here, so only this
// computer's own loopback canvas may change them.
func TestAccessSettingsChangeOnlyFromLoopback(t *testing.T) {
	for _, tc := range []struct {
		mode         auth.Mode
		method, path string
		status       int
	}{
		{auth.Loopback, "PATCH", "/api/v1/local/access/settings", 200},
		{auth.Loopback, "PATCH", "/api/v1/m/" + self + "/access/settings", 200},
		{auth.Loopback, "PATCH", "/api/v1/m/peer/access/settings", 403},
		{auth.Tailnet, "PATCH", "/api/v1/local/access/settings", 403},
		{auth.Tailnet, "PATCH", "/api/v1/m/" + self + "/access/settings", 403},
		{auth.Tailnet, "GET", "/api/v1/local/access/settings", 200},
		{auth.Tailnet, "GET", "/api/v1/m/" + self + "/access/settings", 200},
	} {
		m, err := access.New(t.TempDir(), self)
		if err != nil {
			t.Fatal(err)
		}
		h := auth.Middleware(auth.Config{Mode: tc.mode, Token: "secret", Hosts: func() []string { return []string{"local.test"} }, Source: &tailnettest.Fake{Users: map[string]int64{"100.64.0.2": 7}}, SelfUser: func() int64 { return 7 }})(New(Options{Access: m, Info: func() Info { return Info{ID: self} }}))
		r := httptest.NewRequest(tc.method, "http://local.test"+tc.path, strings.NewReader(`{"allowAccess":"off","folders":[],"allowRemotePluginInstall":false}`))
		r.RemoteAddr = "100.64.0.2:1234"
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
		changed := m.Settings().Mode == "off"
		if want := tc.method == "PATCH" && tc.status == 200; changed != want {
			t.Fatalf("%+v: settings changed = %v, want %v", tc, changed, want)
		}
	}
}
