package testport

import (
	"net"
	"strconv"
	"testing"
)

func TestFreeIsBindableOnEveryAddressAndBelowTheEphemeralRange(t *testing.T) {
	for range 20 {
		port := Free(t)
		if port < 20000 || port >= 32000 {
			t.Fatalf("port %d is outside 20000-31999", port)
		}
		for _, ip := range []string{"127.0.0.1", "127.0.0.2"} {
			l, err := net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
			if err != nil {
				t.Fatalf("%s:%d: %v", ip, port, err)
			}
			l.Close()
		}
	}
}
