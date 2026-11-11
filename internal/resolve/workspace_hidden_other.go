//go:build !windows

package resolve

func hidden(string) bool { return false }
