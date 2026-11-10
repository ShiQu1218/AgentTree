package metrics

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseNvidiaSmiCSV(t *testing.T) {
	gpu, err := ParseNvidiaSmiCSV("NVIDIA GeForce RTX 5080, 37, 2048, 16303\n")
	if err != nil {
		t.Fatal(err)
	}
	if gpu.Name != "NVIDIA GeForce RTX 5080" || *gpu.UsagePercent != 37 || *gpu.VRAMUsedBytes != 2048<<20 || *gpu.VRAMTotalBytes != 16303<<20 {
		t.Fatalf("gpu = %+v", gpu)
	}
}

func TestParseNvidiaSmiNotSupported(t *testing.T) {
	gpu, err := ParseNvidiaSmiCSV("Tesla, [N/A], 100, 200")
	if err != nil || gpu.UsagePercent != nil || *gpu.VRAMUsedBytes != 100<<20 {
		t.Fatalf("gpu = %+v, err = %v", gpu, err)
	}
}

func TestParseNvidiaSmiRejects(t *testing.T) {
	for _, raw := range []string{"", "a,b", "GPU, 150, 1, 2", "GPU, 10, 300, 200", "GPU, -1, 1, 2", ", 1, 1, 2", "GPU, x, 1, 2"} {
		if _, err := ParseNvidiaSmiCSV(raw); err == nil {
			t.Errorf("%q: expected an error", raw)
		}
	}
}

func TestCollectHasMemory(t *testing.T) {
	s := Collect(context.Background())
	if s.MemoryTotalBytes == nil || *s.MemoryTotalBytes == 0 || s.MemoryUsedBytes == nil {
		t.Fatalf("snapshot = %+v", s)
	}
	if time.Since(s.CollectedAt) > time.Minute {
		t.Fatalf("collectedAt = %v", s.CollectedAt)
	}
	if s.CPUPercent != nil && (*s.CPUPercent < 0 || *s.CPUPercent > 100) {
		t.Fatalf("cpu = %v", *s.CPUPercent)
	}
}

func counting() (func(context.Context) Snapshot, *atomic.Int64) {
	var n atomic.Int64
	return func(context.Context) Snapshot { n.Add(1); return Snapshot{CollectedAt: time.Now()} }, &n
}

func TestBrokerIdle(t *testing.T) {
	collect, n := counting()
	NewBroker(collect, 10*time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	if n.Load() != 0 {
		t.Fatalf("collected %d times with no subscriber", n.Load())
	}
}

func TestBrokerDelivers(t *testing.T) {
	collect, _ := counting()
	ch, cancel := NewBroker(collect, 10*time.Millisecond).Subscribe()
	defer cancel()
	for i := 0; i < 2; i++ {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("no snapshot")
		}
	}
}

func TestBrokerStops(t *testing.T) {
	collect, n := counting()
	b := NewBroker(collect, 10*time.Millisecond)
	ch, cancel := b.Subscribe()
	<-ch
	cancel()
	cancel() // a second cancel must not panic
	time.Sleep(30 * time.Millisecond)
	before := n.Load()
	time.Sleep(60 * time.Millisecond)
	if n.Load() != before {
		t.Fatalf("collection continued after the last subscriber left: %d -> %d", before, n.Load())
	}
}

func TestBrokerRestartsAndSharesCollection(t *testing.T) {
	collect, n := counting()
	b := NewBroker(collect, 20*time.Millisecond)
	ch, cancel := b.Subscribe()
	<-ch
	cancel()
	a, cancelA := b.Subscribe()
	c, cancelC := b.Subscribe()
	defer cancelA()
	defer cancelC()
	before := n.Load()
	<-a
	<-c
	<-a
	<-c
	if got := n.Load() - before; got > 4 {
		t.Fatalf("two subscribers caused %d collections for two ticks", got)
	}
}
