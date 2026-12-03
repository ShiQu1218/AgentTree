// Package testport hands tests TCP ports that no other socket is handed by the kernel.
package testport

import (
	"math/rand/v2"
	"net"
	"strconv"
	"testing"
)

// Free returns a port free on every ip (127.0.0.1 and 127.0.0.2 when none is given). It is
// drawn from below every OS's ephemeral range (Linux 32768+, Windows and macOS 49152+):
// a port the kernel handed out for ":0" is free again once probed, and the kernel may give
// it to any other socket, on any address, before the test binds it, failing with
// "address already in use".
func Free(t testing.TB, ips ...string) int {
	t.Helper()
	if len(ips) == 0 {
		ips = []string{"127.0.0.1", "127.0.0.2"}
	}
	for range 200 {
		port := 20000 + rand.IntN(12000)
		if bindableOnAll(ips, port) {
			return port
		}
	}
	t.Fatal("no free port below the ephemeral range")
	return 0
}

func bindableOnAll(ips []string, port int) bool {
	for _, ip := range ips {
		l, err := net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		l.Close()
	}
	return true
}
