package plugin

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proctree"
)

// TestStubbornChild ignores termination requests so Stop must use its full grace.
func TestStubbornChild(t *testing.T) {
	if os.Getenv("AGENTTREE_STUBBORN_CHILD") != "1" {
		return
	}
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	time.Sleep(time.Minute)
	os.Exit(0)
}

func stubbornBackend(t *testing.T, ctx context.Context, count int) *backend {
	t.Helper()
	b := &backend{nodes: map[string]bool{}, children: map[string]*proctree.Process{}, logs: &Logs{}}
	for i := range count {
		id := fmt.Sprintf("node-%d", i)
		b.nodes[id] = true
		spec := marshal(map[string]any{"id": id, "command": []string{os.Args[0], "-test.run=^TestStubbornChild$"}, "env": []string{"AGENTTREE_STUBBORN_CHILD=1"}})
		if _, err := b.handle(ctx, "host.process.start", spec); err != nil {
			t.Fatal(err)
		}
	}
	// Let the children install their signal handlers.
	time.Sleep(300 * time.Millisecond)
	return b
}

func TestProcessStopDoesNotBlockOtherNodes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := stubbornBackend(t, ctx, 1)
	b.nodes["other"] = true
	stopped := make(chan error, 1)
	go func() {
		_, err := b.handle(ctx, "host.process.stop", marshal(map[string]string{"id": "node-0"}))
		stopped <- err
	}()
	time.Sleep(100 * time.Millisecond)
	started := time.Now()
	if _, err := b.handle(ctx, "host.log", marshal(map[string]string{"id": "other", "line": "hello"})); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("host.log blocked %s behind host.process.stop", elapsed)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	b.stopChildren()
}

func TestStopChildrenRunsInParallel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := stubbornBackend(t, ctx, 10)
	started := time.Now()
	b.stopChildren()
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatalf("stopping 10 children took %s", elapsed)
	}
}
