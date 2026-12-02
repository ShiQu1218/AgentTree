package mesh

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/server"
)

type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.n.Add(1)
	return nil, errors.New("counted")
}

// Tunnelled LLM prefill can take minutes before the first header, with or without MCP headers,
// so every local tunnel request uses one pooled transport with a 10 minute header wait (R2).
func TestTunnelForwardUsesPooledLongHeaderTransport(t *testing.T) {
	m := New(Config{CacheDir: t.TempDir(), Log: func(string, ...any) {}})
	tt, ok := m.tunnelTransport.(*http.Transport)
	if !ok || tt.ResponseHeaderTimeout != 10*time.Minute+10*time.Second || m.tunnelTransport == m.forwardTransport {
		t.Fatalf("tunnelTransport = %#v", m.tunnelTransport)
	}
	if ft := m.forwardTransport.(*http.Transport); ft.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("forward header timeout changed: %v", ft.ResponseHeaderTimeout)
	}

	tunnel, forward, remote := &countingTransport{}, &countingTransport{}, &countingTransport{}
	m.tunnelTransport, m.forwardTransport = tunnel, forward
	m.cfg.RemoteClient = &http.Client{Transport: remote}
	m.peers["nB"] = &peer{machine: server.Machine{ID: "nB", State: server.StateOnline}, base: "http://127.0.0.1:1"}
	m.peers["nR"] = &peer{machine: server.Machine{ID: "nR", State: server.StateOnline}, base: "http://127.0.0.1:1", remote: true}
	send := func(machine, path string) {
		h, ok := m.Forward(machine)
		if !ok {
			t.Fatalf("no forwarder for %s", machine)
		}
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
	}
	const tunnelPath = "/api/v1/local/tunnel/0123456789abcdef0123456789abcdef/v1/chat/completions"
	send("nB", tunnelPath)
	send("nB", tunnelPath)
	send("nB", "/api/v1/local/nodes")
	send("nR", tunnelPath)
	if tunnel.n.Load() != 2 || forward.n.Load() != 1 || remote.n.Load() != 1 {
		t.Fatalf("tunnel=%d forward=%d remote=%d", tunnel.n.Load(), forward.n.Load(), remote.n.Load())
	}
}
