package resolve

import "testing"

func TestRefresh(t *testing.T) {
	w := newWorld(t)
	n := w.create("engine", nil)
	w.waitStatus(n.ID, StateStarting)
	before := w.eng.count()
	w.engine.Refresh("missing", n.ID)
	eventually(t, "refreshed node", func() bool { return w.eng.count() > before })
	e := New(Options{})
	e.Refresh("missing")
	// A deleted or unknown node must never enter the dirty set.
	dirty := map[string]bool{}
	e.applyPending(dirty)
	if dirty["missing"] {
		t.Fatal("refreshed unknown node")
	}
}
