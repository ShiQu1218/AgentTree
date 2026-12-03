package daemon

import (
	"net/http"
	"testing"
)

func TestMobileURL(t *testing.T) {
	listening := &http.Server{}
	for _, tc := range []struct {
		name string
		d    *daemon
		want string
	}{
		{"no Tailscale address", &daemon{o: Options{Port: 7700}, id: identity{DNSName: "alpha.tail.ts.net"}}, ""},
		{"address but no listener", &daemon{o: Options{Port: 7700}, ip: "100.64.0.1", id: identity{DNSName: "alpha.tail.ts.net"}}, ""},
		{"MagicDNS name", &daemon{o: Options{Port: 7700}, ip: "100.64.0.1", tailnet: listening, id: identity{DNSName: "Alpha.Tail.ts.net."}}, "http://alpha.tail.ts.net:7700/"},
		{"no name falls back to the address", &daemon{o: Options{Port: 7700}, ip: "100.64.0.1", tailnet: listening}, "http://100.64.0.1:7700/"},
	} {
		if got := tc.d.mobileURL(); got != tc.want {
			t.Errorf("%s: mobileURL() = %q, want %q", tc.name, got, tc.want)
		}
	}
}
