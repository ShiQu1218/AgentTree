//go:build !windows

package proc

import "errors"

// Elevated is always false outside Windows; only Windows has an elevated mode.
func Elevated() bool { return false }

// AdminDir is only defined on Windows.
func AdminDir() (string, error) { return "", errors.New("no administrator folder outside Windows") }
