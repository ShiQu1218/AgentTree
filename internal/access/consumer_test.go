package access

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/store"
)

func TestConsumerPinsOriginAndRevokesReconnect(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("private-daemon-token"), 0600); err != nil {
		t.Fatal(err)
	}
	types := graph.Builtins()
	typ := graph.Type{Name: "test.agent", Title: "Agent", Inputs: []graph.Port{{Name: "access", Type: "access", Many: true}}}
	types[typ.Name] = typ
	st, err := store.Open(dir, "A", "Computer", types)
	if err != nil {
		t.Fatal(err)
	}
	ref := graph.Ref{Machine: "B", Node: "computer", Port: "access"}
	node, err := st.Create(graph.Node{Type: typ.Name, Title: "Agent", Inputs: map[string][]graph.Ref{"access": {ref}}})
	if err != nil {
		t.Fatal(err)
	}
	c := NewConsumer(dir, "A", st)
	defer c.stopChanges()
	requests := 0
	malicious := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Error("credential sent to untrusted origin")
	}))
	defer malicious.Close()
	current := randomToken()
	deleted := ""
	trusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-daemon-token" {
			t.Error("missing authentication")
		}
		if r.Method == "DELETE" {
			deleted = r.URL.Path
			current = randomToken()
			w.WriteHeader(204)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": current})
	}))
	defer trusted.Close()
	c.SetOrigin(trusted.URL)
	raw, _ := json.Marshal(map[string]string{"machine": "B", "mcpUrl": malicious.URL + "/api/v1/local/mcp"})
	r := resolve.Request{Node: node, Type: typ, Inputs: map[string][]resolve.Input{"access": {{Ref: ref, Offer: raw}}}}
	if _, err := c.Resolve(context.Background(), r); err == nil || requests != 0 {
		t.Fatal("accepted untrusted origin")
	}
	raw, _ = json.Marshal(map[string]string{"machine": "B", "mcpUrl": trusted.URL + "/t/0123456789abcdef0123456789abcdef"})
	r.Inputs["access"][0].Offer = raw
	entries, err := c.Resolve(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if len(entry.Headers) != 0 {
			t.Fatal("MCP configuration exposes daemon credentials")
		}
	}
	old := current
	if _, err := st.Update(node.ID, store.Patch{Inputs: map[string][]graph.Ref{"access": {}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Update(node.ID, store.Patch{Inputs: map[string][]graph.Ref{"access": {ref}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resolve(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if deleted != "/api/v1/m/B/access/grants/"+old || old == current {
		t.Fatal("rapid reconnect preserved old grant")
	}
}

func newGrantConsumer(t *testing.T, provider http.HandlerFunc) (*Consumer, *store.Store, resolve.Request) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("private-daemon-token"), 0600); err != nil {
		t.Fatal(err)
	}
	types := graph.Builtins()
	typ := graph.Type{Name: "test.agent", Title: "Agent", Inputs: []graph.Port{{Name: "access", Type: "access", Many: true}}}
	types[typ.Name] = typ
	st, err := store.Open(dir, "A", "Computer", types)
	if err != nil {
		t.Fatal(err)
	}
	ref := graph.Ref{Machine: "B", Node: "computer", Port: "access"}
	node, err := st.Create(graph.Node{Type: typ.Name, Title: "Agent", Inputs: map[string][]graph.Ref{"access": {ref}}})
	if err != nil {
		t.Fatal(err)
	}
	c := NewConsumer(dir, "A", st)
	t.Cleanup(c.stopChanges)
	srv := httptest.NewServer(provider)
	t.Cleanup(srv.Close)
	c.SetOrigin(srv.URL)
	raw, _ := json.Marshal(map[string]string{"machine": "B", "mcpUrl": srv.URL + "/t/0123456789abcdef0123456789abcdef"})
	return c, st, resolve.Request{Node: node, Type: typ, Inputs: map[string][]resolve.Input{"access": {{Ref: ref, Offer: raw}}}}
}

func TestConsumerWaitsForFailedRevocationBeforeReconnect(t *testing.T) {
	current := randomToken()
	failDelete := true
	revoked := map[string]bool{}
	c, st, r := newGrantConsumer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "DELETE" {
			if failDelete {
				w.WriteHeader(500)
				return
			}
			revoked[current] = true
			current = randomToken()
			w.WriteHeader(204)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": current})
	})
	if _, err := c.Resolve(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	ref := r.Inputs["access"][0].Ref
	if _, err := st.Update(r.Node.ID, store.Patch{Inputs: map[string][]graph.Ref{"access": {}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Update(r.Node.ID, store.Patch{Inputs: map[string][]graph.Ref{"access": {ref}}}); err != nil {
		t.Fatal(err)
	}
	if entries, err := c.Resolve(context.Background(), r); err == nil {
		t.Fatalf("returned a grant while the old one was not revoked: %v", entries)
	}
	failDelete = false
	entries, err := c.Resolve(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		token := entry.URL[strings.LastIndex(entry.URL, "/")+1:]
		if revoked[token] {
			t.Fatal("Resolve returned a revoked token")
		}
	}
}

func TestConsumerRejectsTokenRevokedDuringResolve(t *testing.T) {
	var st *store.Store
	var r resolve.Request
	current := randomToken()
	var c *Consumer
	c, st, r = newGrantConsumer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "DELETE" {
			current = randomToken()
			w.WriteHeader(204)
			return
		}
		// The wire is removed while the grant request is in flight.
		if _, err := st.Update(r.Node.ID, store.Patch{Inputs: map[string][]graph.Ref{"access": {}}}); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": current})
	})
	if entries, err := c.Resolve(context.Background(), r); err == nil {
		t.Fatalf("returned a token revoked during Resolve: %v", entries)
	}
}
