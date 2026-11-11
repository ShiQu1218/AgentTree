package mesh

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/server"
)

func TestPeerSnapshotsAndCacheKeepSecretPresence(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{CacheDir: dir})
	m.peers["nB"] = &peer{machine: server.Machine{ID: "nB"}}
	m.handle("nB", event.Event{Type: "snapshot", Data: json.RawMessage(`{"nodes":[{"id":"a","type":"test.secret","fields":{"key":""},"secretSet":["key"]}]}`)})
	check := func(m *Mesh, want string) {
		t.Helper()
		e := snapshotEvent("nB", m.peers["nB"], false)
		if !strings.Contains(string(e.Data), `"secretSet":["`+want+`"]`) {
			t.Fatalf("lost secret presence: %s", e.Data)
		}
	}
	check(m, "key")
	m.handle("nB", event.Event{Type: "node", Data: json.RawMessage(`{"node":{"id":"a","type":"test.secret","fields":{"other":""},"secretSet":["other"]}}`)})
	check(m, "other")
	m.saveCache()
	restored := New(Config{CacheDir: dir})
	check(restored, "other")
}
