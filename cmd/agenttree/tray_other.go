//go:build !windows

package main

func startTray(func()) func() {
	return func() {}
}

func signalTrayClose() bool {
	return false
}
