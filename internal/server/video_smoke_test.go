package server

import (
	"context"
	"encoding/json"
	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/ShiQu1218/AgentTree/internal/store"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"
)

// Explicitly opt in: streams the desktop only to an authenticated loopback browser.
func TestVideoLiveBrowser(t *testing.T) {
	ready := os.Getenv("AGENTTREE_VIDEO_LIVE_READY")
	if ready == "" || !screen.Supported() {
		t.Skip("opt-in Windows GPU desktop/browser check")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	m, err := screen.New(ctx, dir, true, screen.Capture)
	if err != nil {
		t.Fatal(err)
	}
	m.EnableNative()
	st, err := store.Open(dir, "self", "Computer", graph.Builtins())
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.LoadOrCreateToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	api := New(Options{Screen: m, Store: st, Info: func() Info { return Info{ID: "self", Protocol: 2} }, Web: os.DirFS("../web/dist")})
	done := make(chan struct{})
	var once sync.Once
	var host string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__video_test_done" {
			once.Do(func() { close(done) })
			w.WriteHeader(204)
			return
		}
		api.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(auth.Middleware(auth.Config{Mode: auth.Loopback, Token: token, Hosts: func() []string { return []string{host} }})(handler))
	defer srv.Close()
	parsed, _ := url.Parse(srv.URL)
	host = parsed.Host
	raw, _ := json.Marshal(map[string]string{"url": srv.URL, "token": token})
	if err = os.WriteFile(ready, raw, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(ready)
	select {
	case <-done:
	case <-time.After(120 * time.Second):
		t.Fatal("browser did not complete")
	}
}
