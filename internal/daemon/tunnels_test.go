package daemon

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

func tunnelTypes(target string) func(context.Context, Core) error {
	return func(_ context.Context, c Core) error {
		engine := graph.Type{Name: "test.engine", Title: "Engine", Plugin: "test", Outputs: []graph.Port{{Name: "llm", Type: "llm"}}, Fields: []graph.Field{{Name: "enabled", Widget: "toggle", Default: true}}}
		if err := c.Registry.Register(engine, resolve.RuntimeFunc(func(_ context.Context, r resolve.Request) (resolve.Result, error) {
			if r.Node.Fields["enabled"] == false {
				return resolve.Result{}, nil
			}
			raw, _ := json.Marshal(map[string]any{"api": map[string]string{"$tunnel": target}})
			return resolve.Result{Outputs: map[string]json.RawMessage{"llm": raw}}, nil
		})); err != nil {
			return err
		}
		return c.Registry.Register(graph.Type{Name: "test.agent", Title: "Agent", Plugin: "test", Inputs: []graph.Port{{Name: "llm", Type: "llm"}}}, resolve.RuntimeFunc(func(_ context.Context, r resolve.Request) (resolve.Result, error) {
			message := ""
			for _, in := range r.Inputs["llm"] {
				message = string(in.Offer)
			}
			return resolve.Result{Status: resolve.Status{Message: message}}, nil
		}))
	}
}

func TestTunnelsAcrossDaemons(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantAuth := "Bearer model-key"
		if r.URL.Path == "/v1/credentials" {
			wantAuth = ""
		}
		if r.Header.Get("Authorization") != wantAuth || r.Header.Get("Cookie") != "" || r.Header.Get("AgentTree-Tunnel-Authorization") != "" {
			t.Errorf("engine credentials: %v", r.Header)
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, "model:"+r.URL.RawQuery)
		case "/v1/body":
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = w.Write(raw)
		case "/v1/credentials":
			w.WriteHeader(204)
		case "/v1/live":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: ready\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/v1/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			for i := 0; i < 6; i++ {
				time.Sleep(50 * time.Millisecond)
				fmt.Fprintf(w, "data: %d\n\n", i)
				w.(http.Flusher).Flush()
			}
		case "/v1/ws":
			if r.Header.Get("Upgrade") != "websocket" {
				t.Error("missing upgrade")
				w.WriteHeader(400)
				return
			}
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
			_ = rw.Flush()
			for {
				frame := make([]byte, 8)
				if _, err := io.ReadFull(rw, frame); err != nil {
					return
				}
				if frame[0] != 0x81 || frame[1] != 0x82 {
					t.Errorf("unexpected frame: %x", frame)
					return
				}
				_, _ = rw.Write([]byte{0x81, 2, frame[6] ^ frame[2], frame[7] ^ frame[3]})
				if err := rw.Flush(); err != nil {
					return
				}
			}
		default:
			t.Errorf("escaped base path: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(engine.Close)
	testSetup = tunnelTypes(engine.URL + "/v1")
	defer func() { testSetup = nil }()
	port := freePort(t)
	ma, mb := mach("nA", "alpha", "127.0.0.2"), mach("nB", "beta", "127.0.0.3")
	fa, fb := &tailnettest.Fake{Users: users(7)}, &tailnettest.Fake{Users: users(7)}
	fa.Set(tailnet.Status{Self: ma, Peers: []tailnet.Machine{mb}}, nil)
	fb.Set(tailnet.Status{Self: mb, Peers: []tailnet.Machine{ma}}, nil)
	a, b := start(t, fa, port, ""), start(t, fb, port, "")
	eventually(t, "A sees B", func() bool { return stateOf(a.machines(), "nB") == "online" })
	status, raw := b.do("POST", "/api/v1/local/nodes", `{"type":"test.engine","title":"Engine"}`)
	provider := createdID(t, status, raw)
	wire := fmt.Sprintf(`{"llm":[{"machine":"nB","node":%q,"port":"llm"}]}`, provider)
	status, raw = a.do("POST", "/api/v1/local/nodes", `{"type":"test.agent","title":"Agent","inputs":`+wire+`}`)
	agent := createdID(t, status, raw)
	ch := a.events()
	waitURL := func() string {
		var endpoint string
		waitEvent(t, ch, "consumer URL", func(ev event.Event) bool {
			if ev.Machine != "nA" {
				return false
			}
			var state resolve.State
			if ev.Type == "snapshot" {
				var d struct{ States map[string]resolve.State }
				_ = json.Unmarshal(ev.Data, &d)
				state = d.States[agent]
			} else if ev.Type == "state" {
				var d struct {
					ID    string
					State resolve.State
				}
				_ = json.Unmarshal(ev.Data, &d)
				if d.ID != agent {
					return false
				}
				state = d.State
			} else {
				return false
			}
			var offer struct{ API string }
			_ = json.Unmarshal([]byte(state.Status.Message), &offer)
			endpoint = offer.API
			return strings.Contains(endpoint, "/t/")
		})
		return endpoint
	}
	endpoint := waitURL()
	peerEvents := a.events()
	var providerPath string
	waitEvent(t, peerEvents, "sanitized provider state", func(ev event.Event) bool {
		if ev.Machine != "nB" || ev.Type != "snapshot" {
			return false
		}
		var d struct{ States map[string]resolve.State }
		_ = json.Unmarshal(ev.Data, &d)
		offer := d.States[provider].Outputs["llm"].Value
		if len(offer) == 0 {
			return false
		}
		if strings.Contains(string(offer), "127.0.0.1") {
			t.Fatal("provider loopback URL reached peer")
		}
		var data struct {
			API struct {
				Tunnel struct{ Machine, ID string } `json:"$tunnel"`
			}
		}
		if err := json.Unmarshal(offer, &data); err != nil {
			t.Fatal(err)
		}
		providerPath = "/api/v1/local/tunnel/" + data.API.Tunnel.ID + "/models"
		return true
	})
	request := func(raw string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", raw, nil)
		req.Header.Set("Authorization", "Bearer model-key")
		req.Header.Set("Cookie", "agenttree_token="+a.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := request(endpoint + "/models?q=1")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "model:q=1" {
		t.Fatalf("normal request: %d %s", res.StatusCode, body)
	}
	reqToken, _ := http.NewRequest("GET", endpoint+"/credentials", nil)
	reqToken.Header.Set("Authorization", "Bearer "+a.token)
	reqToken.Header.Set("AgentTree-Tunnel-Authorization", "Bearer forged")
	res, errToken := http.DefaultClient.Do(reqToken)
	if errToken != nil {
		t.Fatal(errToken)
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		t.Fatalf("daemon token isolation: %d", res.StatusCode)
	}
	payload := strings.Repeat("x", 128<<10)
	reqBody, _ := http.NewRequest("POST", endpoint+"/body", strings.NewReader(payload))
	reqBody.Header.Set("Authorization", "Bearer model-key")
	res, errBody := http.DefaultClient.Do(reqBody)
	if errBody != nil {
		t.Fatal(errBody)
	}
	body, errBody = io.ReadAll(res.Body)
	res.Body.Close()
	if errBody != nil || res.StatusCode != 200 || string(body) != payload {
		t.Fatalf("large body: %d %d %v", res.StatusCode, len(body), errBody)
	}
	start := time.Now()
	res = request(endpoint + "/stream")
	scanner := bufio.NewScanner(res.Body)
	var times []time.Duration
	for scanner.Scan() {
		if scanner.Text() != "" {
			times = append(times, time.Since(start))
		}
	}
	res.Body.Close()
	if scanner.Err() != nil || len(times) != 6 {
		t.Fatalf("stream: %v %v", times, scanner.Err())
	}
	t.Logf("S3 integration token arrivals: %v", times)
	for i, at := range times {
		if at > time.Duration(i+1)*50*time.Millisecond+150*time.Millisecond {
			t.Fatalf("token %d buffered until %v", i, at)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", endpoint+"/ws", nil)
	req.Header.Set("Authorization", "Bearer model-key")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 101 {
		t.Fatalf("upgrade: %d", res.StatusCode)
	}
	ws := res.Body.(io.ReadWriteCloser)
	upgraded := res
	defer ws.Close()
	_, err = ws.Write([]byte{0x81, 0x82, 1, 2, 3, 4, 'h' ^ 1, 'i' ^ 2})
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, 4)
	_, err = io.ReadFull(ws, frame)
	if err != nil || string(frame) != "\x81\x02hi" {
		t.Fatalf("websocket echo: %x %v", frame, err)
	}
	u, _ := url.Parse(endpoint)
	for _, check := range []struct {
		url, host, origin string
		want              int
	}{
		{endpoint + "/models", "evil.example", "", 403},
		{endpoint + "/models", "", "http://evil.example", 403},
		{b.url + providerPath, "", "", 401},
		{fmt.Sprintf("http://127.0.0.3:%d", port) + u.Path, "", "", 404},
	} {
		req, _ := http.NewRequest("GET", check.url, nil)
		if check.host != "" {
			req.Host = check.host
		}
		req.Header.Set("Origin", check.origin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != check.want {
			t.Fatalf("route %s: %d", check.url, res.StatusCode)
		}
	}
	active := request(endpoint + "/live")
	activeReader := bufio.NewReader(active.Body)
	if _, err := activeReader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if _, err := activeReader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	assertClosed := func(res *http.Response) {
		t.Helper()
		closed := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, res.Body); close(closed) }()
		defer res.Body.Close()
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("revoked stream stayed open")
		}
	}
	status, raw = a.do("PATCH", "/api/v1/local/nodes/"+agent, `{"inputs":{"llm":[]}}`)
	if status != 200 {
		t.Fatalf("unwire: %d %s", status, raw)
	}
	assertClosed(active)
	assertClosed(upgraded)
	res = request(endpoint + "/models")
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("revoked wire: %d", res.StatusCode)
	}
	status, raw = a.do("PATCH", "/api/v1/local/nodes/"+agent, `{"inputs":`+wire+`}`)
	if status != 200 {
		t.Fatalf("rewire: %d %s", status, raw)
	}
	endpoint = waitURL()
	active = request(endpoint + "/live")
	activeReader = bufio.NewReader(active.Body)
	if _, err := activeReader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if _, err := activeReader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	status, raw = b.do("PATCH", "/api/v1/local/nodes/"+provider, `{"fields":{"enabled":false}}`)
	if status != 200 {
		t.Fatalf("stop: %d %s", status, raw)
	}
	assertClosed(active)
	eventually(t, "stopped provider revokes capability", func() bool {
		res := request(endpoint + "/models")
		defer res.Body.Close()
		return res.StatusCode == 404
	})
}

func TestTunnelProviderRejectsForeignUser(t *testing.T) {
	port := freePort(t)
	fake := &tailnettest.Fake{Users: users(9)}
	fake.Set(tailnet.Status{Self: mach("nB", "beta", "127.0.0.3")}, nil)
	start(t, fake, port, "")
	res, err := http.Get(fmt.Sprintf("http://127.0.0.3:%d/api/v1/local/tunnel/%s/models", port, strings.Repeat("a", 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("foreign user: %d", res.StatusCode)
	}
}
