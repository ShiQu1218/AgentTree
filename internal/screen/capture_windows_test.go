package screen

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"testing"
	"time"
)

// This opt-in check reads the current desktop but never saves or prints its pixels.
func TestCaptureDesktop(t *testing.T) {
	if os.Getenv("AGENTTREE_SCREEN_SMOKE") != "1" {
		t.Skip("requires an interactive Windows desktop")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	frames := Capture(ctx)
	start := time.Now()
	for i := 0; i < 5; i++ {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatal("desktop capture stopped")
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(frame))
			if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 1920 || cfg.Height > 1920 {
				t.Fatalf("JPEG dimensions %+v: %v", cfg, err)
			}
		case <-ctx.Done():
			t.Fatal("did not receive five frames")
		}
	}
	t.Logf("5 JPEG frames in %s; primary monitors=%d; system DPI=%d", time.Since(start), call(user, "GetSystemMetrics", 80), call(user, "GetDpiForSystem"))
	cancel()
	for range frames {
	}
}
