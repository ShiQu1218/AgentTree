package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/auth"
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
