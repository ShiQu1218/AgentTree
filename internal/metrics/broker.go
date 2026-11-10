package metrics

import (
	"context"
	"sync"
	"time"
)

// Broker collects snapshots on a timer, but only while someone is listening.
type Broker struct {
	collect  func(context.Context) Snapshot
	interval time.Duration

	mu   sync.Mutex
	subs map[chan Snapshot]struct{}
	stop chan struct{}
}

func NewBroker(collect func(context.Context) Snapshot, interval time.Duration) *Broker {
	return &Broker{collect: collect, interval: interval, subs: map[chan Snapshot]struct{}{}}
}

// Subscribe returns the latest snapshots. A slow subscriber skips snapshots
// rather than delaying the others.
func (b *Broker) Subscribe() (<-chan Snapshot, func()) {
	ch := make(chan Snapshot, 1)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	if len(b.subs) == 1 {
		b.stop = make(chan struct{})
		go b.run(b.stop)
	}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[ch]; !ok {
			return
		}
		delete(b.subs, ch)
		close(ch)
		if len(b.subs) == 0 {
			close(b.stop)
		}
	}
}

func (b *Broker) run(stop <-chan struct{}) {
	ticker := time.NewTicker(b.interval)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), b.interval)
		snapshot := b.collect(ctx)
		cancel()
		b.mu.Lock()
		for ch := range b.subs {
			select {
			case ch <- snapshot:
			default:
			}
		}
		b.mu.Unlock()
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}
