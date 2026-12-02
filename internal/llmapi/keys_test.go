package llmapi

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

func TestBuiltinType(t *testing.T) {
	typ, ok := graph.Builtins().Type("llm-api")
	if !ok {
		t.Fatal("llm-api is not a built-in type")
	}
	if typ.Face != "llm-api" {
		t.Fatalf("face = %q", typ.Face)
	}
	if err := graph.ValidateType(typ); err != nil {
		t.Fatal(err)
	}
	if in, ok := typ.Input("llm"); !ok || in.Type != "llm" || !in.Many {
		t.Fatalf("llm input = %+v", in)
	}
	fields := map[string]graph.Field{}
	for _, f := range typ.Fields {
		fields[f.Name] = f
	}
	for _, name := range []string{"enabled", "access", "port", "publicUrl", "allowCors"} {
		if f, ok := fields[name]; !ok || !f.LoopbackOnly {
			t.Errorf("field %q must exist and be loopback-only: %+v", name, f)
		}
	}
	if f, ok := fields["defaultModel"]; !ok || f.LoopbackOnly {
		t.Errorf("defaultModel must exist and be remotely settable: %+v", f)
	}
	if fields["enabled"].Default != false || fields["allowCors"].Default != false {
		t.Errorf("enabled and allowCors must default to false")
	}
	if fields["access"].Default != "tailnet" || fields["port"].Default != 7720 {
		t.Errorf("access = %v, port = %v", fields["access"].Default, fields["port"].Default)
	}
}

func TestKeyStorePersistenceAtomicAndPermissions(t *testing.T) {
	dir := t.TempDir()
	ks, err := LoadKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ks.Verify("n1", "at_x") {
		t.Fatal("unknown node verified")
	}
	key, err := ks.Ensure("n1")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^at_[0-9a-f]{64}$`).MatchString(key) {
		t.Fatalf("key format: %q", key)
	}
	if again, _ := ks.Ensure("n1"); again != key {
		t.Fatal("Ensure must be idempotent")
	}
	if !ks.Verify("n1", key) || ks.Verify("n1", key+"0") || ks.Verify("n1", "") || ks.Verify("n2", key) {
		t.Fatal("Verify accepted a wrong token")
	}

	reloaded, err := LoadKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Verify("n1", key) {
		t.Fatal("key did not survive reload")
	}

	fresh, err := reloaded.Regenerate("n1")
	if err != nil {
		t.Fatal(err)
	}
	if fresh == key || reloaded.Verify("n1", key) || !reloaded.Verify("n1", fresh) {
		t.Fatal("Regenerate must replace the key")
	}
	if err := reloaded.Delete("n1"); err != nil {
		t.Fatal(err)
	}
	if reloaded.Verify("n1", fresh) {
		t.Fatal("deleted key still verifies")
	}
	if err := reloaded.Delete("n1"); err != nil {
		t.Fatalf("deleting a missing key: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}

	if runtime.GOOS == "windows" {
		return
	}
	path := filepath.Join(dir, "llm-api-keys.json")
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeys(dir); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("group/world-readable key file accepted: %v", err)
	}
}
