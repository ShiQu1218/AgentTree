//go:build !windows

package proc

// savedPath is empty outside Windows, where no saved PATH can be read back.
func savedPath() []string { return nil }

// ReloadPath does nothing outside Windows.
func ReloadPath() {}
