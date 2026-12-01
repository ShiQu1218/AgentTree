//go:build !windows

package screen

// ListDisplays reports no monitors where native capture is unavailable.
func ListDisplays() []Display { return nil }
