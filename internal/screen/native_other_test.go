//go:build !windows

package screen

import (
	"context"
	"errors"
	"testing"
)

func TestNonWindowsStubsReturnErrUnavailable(t *testing.T) {
	if Supported() {
		t.Fatal("Supported() = true on non-windows")
	}
	if _, err := NewDesktop(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("NewDesktop() err = %v, want ErrUnavailable", err)
	}
	var d Desktop
	if err := d.Apply(Input{Type: "key", Code: "KeyA", Down: true}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Apply() err = %v, want ErrUnavailable", err)
	}
	if err := d.Release(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Release() err = %v, want ErrUnavailable", err)
	}
	if _, err := d.ReadClipboard(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ReadClipboard() err = %v, want ErrUnavailable", err)
	}
	if err := d.WriteClipboard("hello"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("WriteClipboard() err = %v, want ErrUnavailable", err)
	}
	if err := d.Close(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Close() err = %v, want ErrUnavailable", err)
	}
	if _, ok := <-CaptureFrames(context.Background()); ok {
		t.Fatal("CaptureFrames channel should be closed on non-windows")
	}
	if _, ok := <-Capture(context.Background()); ok {
		t.Fatal("Capture channel should be closed on non-windows")
	}
}
