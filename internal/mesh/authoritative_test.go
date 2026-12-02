package mesh_test

import (
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/server"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

// drainObserve feeds pending peer lists to the access manager, as the daemon does.
// Snapshots are left out: the test peer has no wired consumer node for Sweep to keep.
func drainObserve(t *testing.T, ch <-chan event.Event, a *access.Manager, machines map[string]map[string]graph.Node, wait time.Duration) (sawMachines bool) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case e := <-ch:
			if e.Type != "machines" {
				continue
			}
			sawMachines = true
			if err := a.Observe(e, machines); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			return sawMachines
		}
	}
}

func TestGrantsSurviveRestartUntilDiscoverySucceeds(t *testing.T) {
	w := newWorld(t)
	w.peer("nB", server.Protocol)
	fake := &tailnettest.Fake{}
	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	a, err := access.New(t.TempDir(), "nSELF")
	if err != nil {
		t.Fatal(err)
	}
	consumer := access.ConsumerRef{Machine: "nB", Node: "agent"}
	token, err := a.Grant(consumer)
	if err != nil {
		t.Fatal(err)
	}
	granted := func() bool {
		again, err := a.Grant(consumer) // returns the existing token while the grant lives
		if err != nil {
			t.Fatal(err)
		}
		return again == token
	}
	m := w.start(fake, "") // empty cache, as with a missing peers.json
	ch, cancel := m.SubscribeAuthoritative()
	defer cancel()
	machines := map[string]map[string]graph.Node{}
	if drainObserve(t, ch, a, machines, 6*poll) {
		t.Fatal("a peer list reached the grant consumer before discovery succeeded")
	}
	if !granted() {
		t.Fatal("grant revoked before discovery succeeded")
	}

	fake.Set(tailnet.Status{Self: selfMachine, Peers: []tailnet.Machine{machine("nB", 7)}}, nil)
	eventually(t, "nB online", func() bool { return state(m, "nB") == "online" })
	if !drainObserve(t, ch, a, machines, 6*poll) {
		t.Fatal("no peer list after discovery succeeded")
	}
	if !granted() {
		t.Fatal("grant of a discovered peer was revoked")
	}

	// Tailscale going down again says nothing about removed peers.
	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	eventually(t, "nB offline", func() bool { return state(m, "nB") == "offline" })
	drainObserve(t, ch, a, machines, 6*poll)
	if !granted() {
		t.Fatal("grant revoked while Tailscale was unavailable")
	}

	// A peer removed from the tailnet loses its grant once discovery says so.
	fake.Set(tailnet.Status{Self: selfMachine}, nil)
	eventually(t, "nB forgotten", func() bool { return len(m.Machines()) == 0 })
	drainObserve(t, ch, a, machines, 6*poll)
	if granted() {
		t.Fatal("grant of a removed peer survived")
	}
}

func TestSwitchedOffPeerKeepsGrantAfterDiscovery(t *testing.T) {
	w := newWorld(t) // nB never answers: it is switched off
	off := machine("nB", 7)
	off.Online = false
	fake := fakeWith(off)
	a, err := access.New(t.TempDir(), "nSELF")
	if err != nil {
		t.Fatal(err)
	}
	consumer := access.ConsumerRef{Machine: "nB", Node: "agent"}
	token, err := a.Grant(consumer)
	if err != nil {
		t.Fatal(err)
	}
	m := w.start(fake, "") // empty cache, as with a missing peers.json
	ch, cancel := m.SubscribeAuthoritative()
	defer cancel()
	machines := map[string]map[string]graph.Node{}
	if !drainObserve(t, ch, a, machines, 6*poll) {
		t.Fatal("no peer list after discovery succeeded")
	}
	if again, _ := a.Grant(consumer); again != token {
		t.Fatal("grant of a switched-off tailnet peer was revoked")
	}
	fake.Set(tailnet.Status{Self: selfMachine}, nil)
	drainObserve(t, ch, a, machines, 6*poll)
	if again, _ := a.Grant(consumer); again == token {
		t.Fatal("grant survived removal from the tailnet")
	}
}
