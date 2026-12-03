package daemon

import (
	"context"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

// Mesh discovery, CallerMachine and the Tailscale banner read the daemon's last poll.
// A brief flap must not reach them as "Tailscale is gone": that took every peer offline
// and cut its stream after one failed poll, while the listener and llm-api rode it out.
func TestLatestKeepsLastStatusThroughBriefFlap(t *testing.T) {
	ctx := context.Background()
	fake := &tailnettest.Fake{}
	l := newLatest(fake)
	if _, err := l.Status(ctx); err == nil {
		t.Fatal("Status before any poll must report Tailscale unavailable")
	}

	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	if _, err := l.refresh(ctx); err == nil {
		t.Fatal("refresh must return the raw failure")
	}
	if _, err := l.Status(ctx); err == nil {
		t.Fatal("a failure before any success must stay visible")
	}

	good := tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2"), Peers: []tailnet.Machine{mach("nB", "beta", "127.0.0.3")}}
	fake.Set(good, nil)
	if _, err := l.refresh(ctx); err != nil {
		t.Fatal(err)
	}

	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	for i := 1; i < tailnetFailLimit; i++ {
		if _, err := l.refresh(ctx); err == nil {
			t.Fatal("refresh must return the raw failure")
		}
		st, err := l.Status(ctx)
		if err != nil || len(st.Peers) != 1 || st.Peers[0].ID != "nB" {
			t.Fatalf("after %d failed polls Status = %+v, %v; want the last good status", i, st, err)
		}
	}
	_, _ = l.refresh(ctx)
	if _, err := l.Status(ctx); err == nil {
		t.Fatalf("after %d failed polls in a row Status must report the failure", tailnetFailLimit)
	}

	fake.Set(good, nil) // recovery resets the count
	_, _ = l.refresh(ctx)
	fake.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	_, _ = l.refresh(ctx)
	if _, err := l.Status(ctx); err != nil {
		t.Fatalf("one failure after recovery: Status err = %v, want the last good status", err)
	}
}
