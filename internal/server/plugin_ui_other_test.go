//go:build !windows

package server

import (
	"os"
	"testing"
)

func linkUIDirectory(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
