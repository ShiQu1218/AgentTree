package access

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
