//go:build !windows

package screen

import "context"

// shortcut: X11 and portal-mediated Wayland capture need a Linux desktop spike before enabling support.
func Supported() bool { return false }

func Capture(context.Context) <-chan []byte { ch := make(chan []byte); close(ch); return ch }
