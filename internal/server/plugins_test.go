package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
)

func TestPluginInventory(t *testing.T) {
	want := []plugin.Info{{Name: "test", Version: "1", Types: []string{"test.node"}}}
	f := newFixture(t, func(o *Options) { o.Plugins = func() []plugin.Info { return want } })
	for _, path := range []string{"/api/v1/local/plugins", "/api/v1/m/" + self + "/plugins"} {
		status, raw := f.do("GET", path, "")
		var got []plugin.Info
		if err := json.Unmarshal(raw, &got); err != nil || status != 200 || len(got) != 1 || got[0].Name != "test" {
			t.Fatalf("%s: %d %s", path, status, raw)
		}
	}
	empty := newFixture(t, nil)
	if status, raw := empty.do("GET", "/api/v1/local/plugins", ""); status != 200 || string(raw) != "[]\n" {
		t.Fatalf("empty: %d %s", status, raw)
	}
}

func TestForwardPlugins(t *testing.T) {
	peers := &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/local/plugins" || r.URL.RawQuery != "test=1" {
			t.Errorf("forwarded URL = %s", r.URL)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials forwarded")
		}
		writeJSON(w, 200, []plugin.Info{{Name: "remote"}})
	})}
	f := newFixture(t, withPeers(peers))
	if status, raw := f.do("GET", "/api/v1/m/nB/plugins?test=1", ""); status != 200 || !json.Valid(raw) {
		t.Fatalf("forward: %d %s", status, raw)
	}
	if status, _ := f.do("GET", "/api/v1/m/nZ/plugins", ""); status != 502 {
		t.Fatalf("offline: %d", status)
	}
}

func TestPluginReloadSendsCanvasTypes(t *testing.T) {
	f, reg := newLiveFixture(t)
	dir := t.TempDir()
	folder := filepath.Join(dir, "plugins", "test")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, "plugin.yaml"), []byte("name: test\nnodes: [{type: test."+name+", title: Test}]\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("old")
	h := plugin.NewHost(reg, dir, nil)
	if err := h.Reload("test"); err != nil {
		t.Fatal(err)
	}
	ch := f.stream("/api/v1/events")
	nextEvent(t, ch, "snapshot")
	write("new")
	if err := h.Reload("test"); err != nil {
		t.Fatal(err)
	}
	for {
		var update struct{ Types []graph.Type }
		if err := json.Unmarshal(nextEvent(t, ch, "types").Data, &update); err != nil {
			t.Fatal(err)
		}
		old, fresh := false, false
		for _, typ := range update.Types {
			old = old || typ.Name == "test.old"
			fresh = fresh || typ.Name == "test.new"
		}
		if fresh && !old {
			break
		}
	}
}
