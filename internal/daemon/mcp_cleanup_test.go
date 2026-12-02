package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

func TestStartupRemovesLeftoverMCPConfigs(t *testing.T) {
	dir := t.TempDir()
	leftover := filepath.Join(dir, "mcp-123.json")
	keep := filepath.Join(dir, "notes-mcp.json")
	for _, path := range []string{leftover, keep} {
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	start(t, fake, freePort(t), dir)
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("leftover MCP config still present: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
}
