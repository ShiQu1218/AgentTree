//go:build !windows

package screen

import "context"

// shortcut: X11 and portal-mediated Wayland capture need a Linux desktop spike before enabling support.
func Supported() bool { return false }

func CaptureFrames(context.Context) <-chan Frame {
	ch := make(chan Frame)
	close(ch)
	return ch
}

func CaptureFramesWithCursor(ctx context.Context) <-chan Frame { return CaptureFrames(ctx) }

func CaptureDisplayFrames(context.Context, int) <-chan Frame {
	ch := make(chan Frame)
	close(ch)
	return ch
}

func Capture(context.Context) <-chan []byte {
	ch := make(chan []byte)
	close(ch)
	return ch
}
