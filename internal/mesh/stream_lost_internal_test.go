package mesh

import (
	"context"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/server"
)

// A lost stream says nothing the probes do not: the next poll reconnects a peer that
// still answers, and takes offline one that misses offlineAfter probes in a row. So a
// lost stream never changes the peer's state, and no subscriber hears about it.
func TestLostStreamKeepsPeerOnline(t *testing.T) {
	m := New(Config{CacheDir: t.TempDir(), Log: func(string, ...any) {}})
	m.discovered = true
	m.peers["nB"] = &peer{machine: server.Machine{ID: "nB", State: server.StateOnline}}
	auth, cancelAuth := m.SubscribeAuthoritative()
	defer cancelAuth()
	all, cancelAll := m.SubscribeQuiet()
	defer cancelAll()
	<-auth
	<-all
	for i := 1; i <= 2*offlineAfter; i++ {
		m.stream(context.Background(), "nB", "http://127.0.0.1:1", false, false) // refused at once
		if st := m.peers["nB"].machine.State; st != server.StateOnline {
			t.Fatalf("after %d lost stream(s): state %s, want online", i, st)
		}
	}
	select {
	case e := <-all:
		t.Fatalf("subscriber got %q after lost streams", e.Type)
	case e := <-auth:
		t.Fatalf("authoritative subscriber got %q after lost streams", e.Type)
	default:
	}
}
