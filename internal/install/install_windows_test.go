package install

import (
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestRunKeyRoundTrip(t *testing.T) {
	if os.Getenv("AGENTTREE_TEST_AUTOSTART") != "1" {
		t.Skip("set AGENTTREE_TEST_AUTOSTART=1 to test the real start-at-sign-in registry")
	}
	const name = "AgentTreeTestValue"
	path := `C:\Users\someone\AppData\Local\AgentTree\agenttree.exe`
	t.Cleanup(func() { _ = unregisterAs(name) })
	if err := registerAs(name, path); err != nil {
		t.Fatal(err)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	got, _, err := key.GetStringValue(name)
	if err != nil || got != `"`+path+`" start` {
		t.Fatalf("value = %q, err = %v", got, err)
	}
	if err := unregisterAs(name); err != nil {
		t.Fatal(err)
	}
	if _, _, err := key.GetStringValue(name); err != registry.ErrNotExist {
		t.Fatalf("value still present: %v", err)
	}
	if err := unregisterAs(name); err != nil {
		t.Fatalf("removing a missing value must not fail: %v", err)
	}
}
