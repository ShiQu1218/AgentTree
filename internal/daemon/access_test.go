package daemon

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

func TestRemoteExecutionPolicy(t *testing.T) {
	a, b, _, _ := pair(t)
	eventually(t, "A sees B", func() bool { return stateOf(a.machines(), "nB") == "online" })
	if _, raw := b.do("GET", "/api/v1/local/access/settings", ""); !strings.Contains(string(raw), `"allowRemotePluginInstall":false`) {
		t.Fatal("remote plugin installation must default to off")
	}
	for _, mode := range []string{"off", "folders", "on"} {
		for _, enabled := range []bool{false, true} {
			body, _ := json.Marshal(map[string]any{"allowAccess": mode, "folders": []string{}, "allowRemotePluginInstall": enabled})
			if status, raw := b.do("PATCH", "/api/v1/local/access/settings", string(body)); status != 200 {
				t.Fatalf("settings: %d %s", status, raw)
			}
			stored, err := access.New(b.dir, "nB")
			if err != nil || stored.Settings().AllowRemotePluginInstall != enabled {
				t.Fatal("remote plugin policy not persisted", err)
			}
			for _, tc := range []struct {
				method, path, body string
				allowed            int
			}{
				{"POST", "plugins", `{}`, 503},
				{"DELETE", "plugins/test", "", 503},
				{"GET", "sessions/missing/ws", "", 404},
			} {
				want := tc.allowed
				if tc.path == "sessions/missing/ws" && mode != "on" || tc.path != "sessions/missing/ws" && !enabled {
					want = 403
				}
				if status, raw := a.do(tc.method, "/api/v1/m/nB/"+tc.path, tc.body); status != want {
					t.Fatalf("remote %s %s mode=%s enabled=%v: %d %s", tc.method, tc.path, mode, enabled, status, raw)
				}
				if status, raw := b.do(tc.method, "/api/v1/local/"+tc.path, tc.body); status != tc.allowed {
					t.Fatalf("loopback %s: %d %s", tc.path, status, raw)
				}
			}
			if status, _ := a.do("PATCH", "/api/v1/m/nB/access/settings", string(body)); status != 403 {
				t.Fatal("forwarded settings accepted")
			}
		}
	}
}

func TestAccessSettingsListenerBoundary(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{Users: users(7)}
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
