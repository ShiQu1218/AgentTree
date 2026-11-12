package daemon

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

func TestAccessSettingsListenerBoundary(t *testing.T) {
	port := freePort(t)
	fake := &tailnet.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nB", "beta", "127.0.0.3")}, nil)
	b := start(t, fake, port, "")
	for _, path := range []string{"/api/v1/local/access/settings", "/api/v1/m/nB/access/settings"} {
		r, _ := http.NewRequest("PATCH", "http://127.0.0.3:"+strconv.Itoa(port)+path, strings.NewReader(`{"allowAccess":"off","folders":[]}`))
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("tailnet settings status: %d", res.StatusCode)
		}
	}
	if status, _ := b.do("PATCH", "/api/v1/local/access/settings", `{"allowAccess":"off","folders":[]}`); status != 200 {
		t.Fatal("loopback settings denied")
	}
	for _, path := range []string{"/api/v1/local/mcp", "/api/v1/local/mcp/", "/api/v1/local/mcp/wrong"} {
		res, err := http.Post(b.url+path, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 404 {
			t.Fatalf("unauthenticated MCP status: %d", res.StatusCode)
		}
		if status, _ := b.do("POST", path, `{}`); status != 404 {
			t.Fatalf("unknown wire token status: %d", status)
		}
	}
}
