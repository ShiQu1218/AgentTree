package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/plugins"
	"github.com/coder/websocket"
)

func TestAgentNetworkHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_NETWORK_AGENT") != "1" {
		return
	}
	endpoint := os.Getenv("AGENTTREE_API_BASE")
	fmt.Println("BASE:" + endpoint)
	root := os.Getenv("ANTHROPIC_BASE_URL")
	fmt.Println("ROOT:" + root)
	res, err := http.Get(endpoint + "/models")
	if err != nil {
		fmt.Println("FAILED:" + err.Error())
		os.Exit(1)
	}
	raw, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 {
		os.Exit(2)
	}
	res, err = http.Post(root+"/v1/messages", "application/json", strings.NewReader(`{"model":"remote-model","messages":[]}`))
	if err != nil {
		fmt.Println("FAILED:" + err.Error())
		os.Exit(3)
	}
	message, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 {
		fmt.Printf("MESSAGE_FAILED:%d %s\n", res.StatusCode, message)
		os.Exit(4)
	}
	fmt.Println("MESSAGE:" + string(message))
	cwd, _ := os.Getwd()
	fmt.Println("CWD:" + cwd)
	fmt.Println("MODEL:" + string(raw))
	b := make([]byte, 1024)
	for {
		n, err := os.Stdin.Read(b)
		if n > 0 {
			fmt.Println("ECHO:" + string(b[:n]))
		}
		if err != nil {
			os.Exit(0)
		}
	}
}

func TestAgentAcrossDaemons(t *testing.T) {
	requests := make(chan string, 4)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/models":
			_, _ = io.WriteString(w, "remote-model")
		case r.Method == "POST" && r.URL.Path == "/v1/messages":
			_, _ = io.WriteString(w, "remote-message")
		default:
			t.Errorf("unexpected engine request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer model.Close()
	testSetup = func(ctx context.Context, c Core) error {
		typ := graph.Type{Name: "test.engine", Title: "Engine", Plugin: "test", Outputs: []graph.Port{{Name: "llm", Type: "llm"}}}
		if err := c.Registry.Register(typ, resolve.RuntimeFunc(func(context.Context, resolve.Request) (resolve.Result, error) {
			raw, _ := json.Marshal(map[string]any{"apiBase": map[string]string{"$tunnel": model.URL + "/v1"}, "apiRoot": map[string]string{"$tunnel": model.URL}, "model": "remote-model"})
			return resolve.Result{Outputs: map[string]json.RawMessage{"llm": raw}}, nil
		})); err != nil {
			return err
		}
		// Exercise the shipped Claude manifest, replacing only the executable with a fake CLI.
		if err := plugins.Install(c.DataDir); err != nil {
			return err
		}
		manifest, err := plugin.Load(filepath.Join(c.DataDir, "plugins", "claude-code"))
		if err != nil {
			return err
		}
		agent := manifest.Nodes[0]
		agent.PTY["command"] = os.Args[0]
		agent.PTY["args"] = []string{"-test.run=^TestAgentNetworkHelper$"}
		agent.PTY["env"] = map[string]string{"AGENTTREE_NETWORK_AGENT": "1", "AGENTTREE_API_BASE": "{input.llm.apiBase}"}
		runtime, err := plugin.NewPTYs(c.Sessions, c.Engine, c.Self).Runtime(manifest, agent, "")
		if err != nil {
			return err
		}
		return c.Registry.Register(agent.Type, runtime)
	}
	defer func() { testSetup = nil }()
	a, b, _, _ := pair(t)
	eventually(t, "A sees B", func() bool { return stateOf(a.machines(), "nB") == "online" })
	status, raw := b.do("POST", "/api/v1/local/nodes", `{"type":"test.engine","title":"Engine"}`)
	engine := createdID(t, status, raw)
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]any{"type": "workspace", "title": "Workspace", "fields": map[string]any{"path": dir}, "inputs": map[string]any{"host": []graph.Ref{{Machine: "nA", Node: "computer", Port: "host"}}}})
	status, raw = a.do("POST", "/api/v1/local/nodes", string(body))
	workspace := createdID(t, status, raw)
	body, _ = json.Marshal(map[string]any{"type": "claude-code.agent", "title": "Agent", "fields": map[string]any{"model": "remote-model"}, "inputs": map[string]any{
		"host": []graph.Ref{{Machine: "nA", Node: "computer", Port: "host"}}, "workspace": []graph.Ref{{Machine: "nA", Node: workspace, Port: "workspace"}}, "llm": []graph.Ref{{Machine: "nB", Node: engine, Port: "llm"}},
	}})
	status, raw = a.do("POST", "/api/v1/local/nodes", string(body))
	agent := createdID(t, status, raw)
	ch := a.events()
	waitEvent(t, ch, "agent configuration", func(ev event.Event) bool {
		if ev.Machine != "nA" {
			return false
		}
		if ev.Type == "snapshot" {
			var d struct{ States map[string]resolve.State }
			_ = json.Unmarshal(ev.Data, &d)
			return d.States[agent].Status.State == "ok"
		}
		if ev.Type == "state" {
			var d struct {
				ID    string
				State resolve.State
			}
			_ = json.Unmarshal(ev.Data, &d)
			return d.ID == agent && d.State.Status.State == "ok"
		}
		return false
	})
	status, raw = a.do("POST", "/api/v1/local/nodes/"+agent+"/call/models", `{}`)
	if status != 200 || !strings.Contains(string(raw), "remote-model") {
		t.Fatalf("models: %d %s", status, raw)
	}
	status, raw = a.do("POST", "/api/v1/local/nodes/"+agent+"/call/start", `{}`)
	if status != 200 {
		t.Fatalf("start: %d %s", status, raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var conn *websocket.Conn
	for ctx.Err() == nil {
		var err error
		conn, _, err = websocket.Dial(ctx, strings.Replace(a.url, "http:", "ws:", 1)+"/api/v1/m/nA/sessions/"+agent+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + a.token}, "Origin": []string{a.url}}})
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conn == nil {
		t.Fatal("agent did not open its terminal")
	}
	defer conn.CloseNow()
	var out strings.Builder
	for !strings.Contains(out.String(), "MODEL:remote-model") || !strings.Contains(out.String(), "MESSAGE:remote-message") {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("terminal: %v %s", err, out.String())
		}
		out.Write(data)
	}
	if !strings.Contains(out.String(), "ROOT:"+a.url+"/t/") || !strings.Contains(out.String(), "BASE:"+a.url+"/t/") || strings.Contains(out.String(), model.URL) || !strings.Contains(out.String(), "CWD:"+dir) {
		t.Fatal(out.String())
	}
	for _, want := range []string{"GET /v1/models", "POST /v1/messages"} {
		select {
		case got := <-requests:
			if got != want {
				t.Fatalf("engine request: got %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatal("engine request missing")
		}
	}
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("hello\r\n")); err != nil {
		t.Fatal(err)
	}
	for !strings.Contains(out.String(), "ECHO:hello") {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(data)
	}
	status, raw = a.do("POST", "/api/v1/local/nodes/"+agent+"/call/stop", `{}`)
	if status != 200 {
		t.Fatalf("stop: %d %s", status, raw)
	}
}
