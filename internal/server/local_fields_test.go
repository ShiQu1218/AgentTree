package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/auth"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/store"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

func TestLocalFieldsNeedThisComputersCanvas(t *testing.T) {
	types := graph.Builtins()
	types["test.engine"] = graph.Type{Name: "test.engine", Title: "Engine", Fields: []graph.Field{
		{Name: "cli", Widget: "text", Default: "engine", Local: true},
		{Name: "model", Widget: "text"},
	}}
	st, err := store.Open(t.TempDir(), self, "Computer", types)
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Store: st, Types: fixedTypes(graph.SortedTypes(types)), Info: func() Info { return Info{ID: self, Name: "alpha"} }})
	serve := func(mode auth.Mode) *httptest.Server {
		srv := httptest.NewServer(auth.Middleware(auth.Config{
			Mode:     mode,
			Token:    "secret",
			Hosts:    func() []string { return []string{"local.test"} },
			Source:   &tailnet.Fake{Users: map[string]int64{"127.0.0.1": 7}},
			SelfUser: func() int64 { return 7 },
		})(h))
		t.Cleanup(srv.Close)
		return srv
	}
	do := func(srv *httptest.Server, method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Host = "local.test"
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(raw)
	}
	local, remote := serve(auth.Loopback), serve(auth.Tailnet)

	// A peer may add the node and change ordinary fields, but not name the program.
	status, raw := do(remote, "POST", "/api/v1/local/nodes", `{"type":"test.engine","title":"Engine","fields":{"cli":"/tmp/evil"}}`)
	if status != http.StatusForbidden {
		t.Fatalf("remote create with cli: %d %s", status, raw)
	}
	status, raw = do(remote, "POST", "/api/v1/local/nodes", `{"type":"test.engine","title":"Engine","fields":{"model":"m"}}`)
	if status != http.StatusCreated {
		t.Fatalf("remote create: %d %s", status, raw)
	}
	var n graph.Node
	if err := json.Unmarshal([]byte(raw), &n); err != nil {
		t.Fatal(err)
	}
	if status, raw = do(remote, "PATCH", "/api/v1/local/nodes/"+n.ID, `{"fields":{"cli":"other"}}`); status != http.StatusForbidden {
		t.Fatalf("remote patch cli: %d %s", status, raw)
	}
	if status, raw = do(remote, "PATCH", "/api/v1/local/nodes/"+n.ID, `{"fields":{"model":"m2"}}`); status != http.StatusOK {
		t.Fatalf("remote patch model: %d %s", status, raw)
	}

	// This computer's own canvas may set it.
	if status, raw = do(local, "PATCH", "/api/v1/local/nodes/"+n.ID, `{"fields":{"cli":"/opt/engine"}}`); status != http.StatusOK {
		t.Fatalf("local patch cli: %d %s", status, raw)
	}
	if stored, _ := st.Get(n.ID); stored.Fields["cli"] != "/opt/engine" {
		t.Fatalf("cli = %v", stored.Fields["cli"])
	}
}
