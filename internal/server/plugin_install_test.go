package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
)

func TestPluginInstallRoutes(t *testing.T) {
	for _, base := range []string{"/api/v1/local/plugins", "/api/v1/m/" + self + "/plugins"} {
		calls := 0
		f := newFixture(t, func(o *Options) {
			o.Access, _ = access.New(t.TempDir(), self)
			if err := o.Access.SetSettings(access.Settings{Mode: "on", AllowRemotePluginInstall: true}); err != nil {
				t.Fatal(err)
			}
			o.InstallPlugin = func(ctx context.Context, url, commit string, replace bool) (plugin.Info, error) {
				calls++
				if url != "https://example.com/repo" || commit != "abc" || !replace {
					t.Errorf("wrong args: %s %s %v", url, commit, replace)
				}
				return plugin.Info{Name: "test"}, nil
			}
			o.UninstallPlugin = func(name string) error {
				if name != "test" {
					return fmt.Errorf("wrong name")
				}
				calls++
				return nil
			}
		})
		if status, raw := f.do("POST", base, `{"url":"https://example.com/repo","commit":"abc","replace":true}`); status != 200 {
			t.Fatalf("install: %d %s", status, raw)
		}
		if status, raw := f.do("DELETE", base+"/test", ""); status != 204 {
			t.Fatalf("uninstall: %d %s", status, raw)
		}
		for _, body := range []string{`{"url":"x","unexpected":true}`, `{} {}`, `broken`} {
			if status, _ := f.do("POST", base, body); status != 400 {
				t.Fatalf("body %s: %d", body, status)
			}
		}
		if status, _ := f.do("DELETE", base+"/Bad", ""); status != 400 {
			t.Fatalf("unsafe name: %d", status)
		}
		if calls != 2 {
			t.Fatalf("calls = %d", calls)
		}
	}
}

func TestForwardPluginWrites(t *testing.T) {
	for _, method := range []string{"POST", "DELETE"} {
		suffix, body := "", `{"url":"https://example.com/repo"}`
		if method == "DELETE" {
			suffix, body = "/test", ""
		}
		peers := &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if r.Method != method || r.URL.Path != "/api/v1/local/plugins"+suffix || string(raw) != body {
				t.Errorf("bad forward: %s %s %s", r.Method, r.URL, raw)
			}
			w.WriteHeader(204)
		})}
		f := newFixture(t, withPeers(peers))
		if status, raw := f.do(method, "/api/v1/m/nB/plugins"+suffix, body); status != 204 {
			t.Fatalf("forward: %d %s", status, raw)
		}
	}
}
