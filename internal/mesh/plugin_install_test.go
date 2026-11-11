package mesh_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/mesh"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func TestPluginInstallForwardAllowsDownloadTime(t *testing.T) {
	w := newWorld(t)
	st, err := store.Open(t.TempDir(), "nB", "beta", graph.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	api := server.New(server.Options{Store: st, Info: func() server.Info { return server.Info{ID: "nB", Protocol: server.Protocol} }})
	w.serve("nB", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/v1/local/plugins" {
			time.Sleep(100 * time.Millisecond)
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		api.ServeHTTP(rw, r)
	}))
	transport := &http.Transport{ResponseHeaderTimeout: 30 * time.Millisecond}
	defer transport.CloseIdleConnections()
	m := mesh.New(mesh.Config{Source: fakeWith(machine("nB", 7)), Protocol: server.Protocol, Poll: poll, CacheDir: t.TempDir(), BaseURL: w.baseURL, Log: w.logf, Client: &http.Client{Transport: transport}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
	forward, ok := m.Forward("nB")
	if !ok {
		t.Fatal("missing forwarder")
	}
	rec := httptest.NewRecorder()
	forward.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/local/plugins", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("install timed out: %d %s", rec.Code, rec.Body.String())
	}
	if transport.ResponseHeaderTimeout != 30*time.Millisecond {
		t.Fatal("shared transport changed")
	}
}
