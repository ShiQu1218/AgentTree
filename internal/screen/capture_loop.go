package screen

import (
	"context"
	"log"
	"time"
)

const (
	captureRetryDelay       = 250 * time.Millisecond
	captureErrorLogInterval = 30 * time.Second
)

// captureLoop sends a frame every interval until ctx ends. A failed capture, common
// while the desktop is locked, behind UAC or changing resolution, is retried after
// retry instead of ending the stream; repeated errors are logged at most once per
// captureErrorLogInterval.
func captureLoop(ctx context.Context, frames chan<- Frame, capture func() (Frame, error), interval, retry time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastLog time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		frame, err := capture()
		if err != nil {
			if now := time.Now(); now.Sub(lastLog) >= captureErrorLogInterval {
				lastLog = now
				log.Printf("screen: %v; retrying", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
			continue
		}
		select {
		case frames <- frame:
		case <-ctx.Done():
			return
		}
	}
}
