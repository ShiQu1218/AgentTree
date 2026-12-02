package llmapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// keepAliveInterval is how long a stream may stay silent before an SSE comment is sent.
// Cloudflare ends a request that sends nothing for about 100 seconds, and LM Studio sends
// nothing while it loads a model just in time.
var keepAliveInterval = 15 * time.Second

const maxStreamError = 64 << 10

// keepAliveWriter wraps the answer to a "stream": true request. When the backend stays silent
// it answers 200 text/event-stream itself and writes ": keep-alive" comments, only ever
// between events. A backend error that arrives after that is sent as one "data:" event,
// the way OpenAI streams report errors.
type keepAliveWriter struct {
	w      http.ResponseWriter
	rc     *http.ResponseController
	header http.Header // the backend's headers; w is only touched under mu

	mu        sync.Mutex
	committed bool // this writer sent the 200 headers
	gotHeader bool // the backend's status arrived
	failed    bool // the backend failed after commit: its body is collected in errBody
	errBody   bytes.Buffer
	last      time.Time // last write to the client
	between   bool      // the last bytes written ended an SSE event

	stop chan struct{}
	done chan struct{}
}

func newKeepAliveWriter(w http.ResponseWriter) *keepAliveWriter {
	k := &keepAliveWriter{w: w, rc: http.NewResponseController(w), header: http.Header{}, last: time.Now(), between: true,
		stop: make(chan struct{}), done: make(chan struct{})}
	go k.loop()
	return k
}

func (k *keepAliveWriter) Header() http.Header { return k.header }

func (k *keepAliveWriter) WriteHeader(code int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writeHeaderLocked(code)
}

func (k *keepAliveWriter) writeHeaderLocked(code int) {
	if k.gotHeader {
		return
	}
	k.gotHeader = true
	if !k.committed {
		h := k.w.Header()
		for key, v := range k.header {
			h[key] = v
		}
		k.w.WriteHeader(code)
	} else if code >= 400 {
		k.failed = true
	}
}

func (k *keepAliveWriter) Write(p []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writeHeaderLocked(http.StatusOK)
	if k.failed {
		k.errBody.Write(p[:min(len(p), maxStreamError-k.errBody.Len())])
		return len(p), nil
	}
	n, err := k.w.Write(p)
	if n > 0 {
		k.last = time.Now()
		k.between = bytes.HasSuffix(p[:n], []byte("\n\n")) || bytes.HasSuffix(p[:n], []byte("\r\n\r\n"))
	}
	return n, err
}

func (k *keepAliveWriter) Flush() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.failed {
		_ = k.rc.Flush()
	}
}

func (k *keepAliveWriter) loop() {
	defer close(k.done)
	t := time.NewTicker(keepAliveInterval / 2)
	defer t.Stop()
	for {
		select {
		case <-k.stop:
			return
		case <-t.C:
			k.ping()
		}
	}
}

func (k *keepAliveWriter) ping() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failed || !k.between || time.Since(k.last) < keepAliveInterval {
		return
	}
	if !k.gotHeader && !k.committed {
		h := k.w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Del("Content-Length")
		k.w.WriteHeader(http.StatusOK)
		k.committed = true
	}
	if _, err := k.w.Write([]byte(": keep-alive\n\n")); err == nil {
		_ = k.rc.Flush()
	}
	k.last = time.Now()
}

// finish stops the pings and sends a collected backend error as a stream event.
func (k *keepAliveWriter) finish() {
	close(k.stop)
	<-k.done
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.failed {
		return
	}
	var compact bytes.Buffer
	if json.Compact(&compact, k.errBody.Bytes()) != nil {
		compact.Reset()
		data, _ := json.Marshal(map[string]any{"error": map[string]any{"message": "The LLM backend failed: " + k.errBody.String(), "type": "upstream_error", "code": "upstream_error"}})
		compact.Write(data)
	}
	_, _ = k.w.Write([]byte("data: " + compact.String() + "\n\n"))
	_ = k.rc.Flush()
}
