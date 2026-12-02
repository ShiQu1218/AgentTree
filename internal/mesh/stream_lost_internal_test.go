package mesh

import (
	"context"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/server"
)

// A lost stream is not a discovery result: the list it would send can be the disk
// cache or leave out switched-off peers, so grant consumers must not see it.
func TestLostStreamSendsNoPeerListToAuthoritativeSubscribers(t *testing.T) {
	m := New(Config{CacheDir: t.TempDir(), Log: func(string, ...any) {}})
	m.discovered = true
	m.peers["nB"] = &peer{machine: server.Machine{ID: "nB", State: server.StateOnline}, lostStreams: offlineAfter - 1} // its last grace
	auth, cancelAuth := m.SubscribeAuthoritative()
	defer cancelAuth()
	all, cancelAll := m.SubscribeQuiet()
	defer cancelAll()
	<-auth
	<-all
	m.stream(context.Background(), "nB", "http://127.0.0.1:1", false, false) // refused at once
	if e := <-all; e.Type != "machines" {
		t.Fatalf("canvas subscriber got %q, want machines", e.Type)
	}
	select {
	case e := <-auth:
		t.Fatalf("authoritative subscriber got %q after a lost stream", e.Type)
	default:
	}
}

// A lost stream is one miss, like a failed probe: an online peer stays online, with its
// wires, until it misses offlineAfter times in a row.
func TestLostStreamTakesPeerOfflineOnlyAfterGrace(t *testing.T) {
	m := New(Config{CacheDir: t.TempDir(), Log: func(string, ...any) {}})
	m.peers["nB"] = &peer{machine: server.Machine{ID: "nB", State: server.StateOnline}}
	for i := 1; i < offlineAfter; i++ {
		m.stream(context.Background(), "nB", "http://127.0.0.1:1", false, false) // refused at once
		if p := m.peers["nB"]; p.machine.State != server.StateOnline || p.lostStreams != i {
			t.Fatalf("after %d lost stream(s): state %s, lost %d", i, p.machine.State, p.lostStreams)
		}
	}
	m.stream(context.Background(), "nB", "http://127.0.0.1:1", false, false)
	if st := m.peers["nB"].machine.State; st != server.StateOffline {
		t.Fatalf("after %d lost streams: state %s, want offline", offlineAfter, st)
	}
	if m.peers["nB"].lostStreams != 0 {
		t.Fatal("an offline peer still counts lost streams")
	}
}
