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

func TestAddAndRemovePathEntry(t *testing.T) {
	dir := `C:\Users\someone\AppData\Local\AgentTree`
	next, changed := addPathEntry("", dir)
	if !changed || next != dir {
		t.Fatalf("add empty: got (%q, %v)", next, changed)
	}
	next, changed = addPathEntry(`C:\Windows\System32;`+dir+`\`, dir)
	if changed {
		t.Fatalf("duplicate path should not change: %q", next)
	}
	next, changed = addPathEntry(`C:\Windows\System32;C:\Go\bin`, dir)
	if !changed || next != `C:\Windows\System32;C:\Go\bin;`+dir {
		t.Fatalf("append: got (%q, %v)", next, changed)
	}
	removed, changed := removePathEntry(next, dir)
	if !changed || removed != `C:\Windows\System32;C:\Go\bin` {
		t.Fatalf("remove: got (%q, %v)", removed, changed)
	}
	_, changed = removePathEntry(`C:\Windows\System32`, dir)
	if changed {
		t.Fatal("removing absent entry reported changed")
	}
}
