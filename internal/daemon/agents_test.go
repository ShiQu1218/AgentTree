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

	"github.com/ShiQu1218/AgentTree/internal/access"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/plugin"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/plugins"
	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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
	if path := os.Getenv("AGENTTREE_ACCESS_FILE"); path != "" {
		var config struct {
			Servers map[string]access.MCPEntry `json:"mcpServers"`
		}
		for i, arg := range os.Args {
			if arg == "--mcp-config" && i+1 < len(os.Args) {
				raw, err := os.ReadFile(os.Args[i+1])
				if err != nil {
					os.Exit(5)
				}
				if json.Unmarshal(raw, &config) != nil {
					os.Exit(6)
				}
			}
		}
		if len(config.Servers) == 0 {
			os.Exit(7)
		}
		for _, entry := range config.Servers {
			if len(entry.Headers) != 0 {
				fmt.Println("ACCESS_FAILED:daemon credentials in MCP config")
				os.Exit(11)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			s, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: entry.URL, HTTPClient: &http.Client{Transport: accessHeaders(entry.Headers)}}, nil)
			if err != nil {
				fmt.Println("ACCESS_FAILED:" + err.Error())
				os.Exit(8)
			}
			result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "files_read", Arguments: map[string]any{"path": path}})
			if err != nil || result.IsError {
				fmt.Printf("ACCESS_FAILED:%v %+v\n", err, result)
				os.Exit(9)
			}
			for _, content := range result.Content {
				if text, ok := content.(*mcp.TextContent); ok {
					fmt.Println("ACCESS:" + text.Text)
				}
			}
			if strings.Contains(entry.URL, "/t/") {
				result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "command_run", Arguments: map[string]any{"argv": []string{os.Args[0], "-test.run=^TestAccessSlowCommand$", "--", "access-slow"}, "timeout": 45}})
				if err != nil || result.IsError {
					fmt.Println("COMMAND_FAILED")
					os.Exit(10)
				}
				fmt.Println("COMMAND:completed-after-30-seconds")
			}
			s.Close()
			cancel()
		}
	}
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

func TestAccessSlowCommand(t *testing.T) {
	if os.Args[len(os.Args)-1] == "access-slow" {
		time.Sleep(31 * time.Second)
		fmt.Println("done")
		os.Exit(0)
	}
}

type accessHeaders map[string]string

func (h accessHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestAgentAcrossDaemons(t *testing.T) {
	consumers := map[string]*access.Consumer{}
	remoteFile := filepath.Join(t.TempDir(), "remote.txt")
	if err := os.WriteFile(remoteFile, []byte("remote-access-file"), 0600); err != nil {
		t.Fatal(err)
	}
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
		agent.PTY["args"] = []string{"-test.run=^TestAgentNetworkHelper$", "--"}
		agent.PTY["env"] = map[string]string{"AGENTTREE_NETWORK_AGENT": "1", "AGENTTREE_API_BASE": "{input.llm.apiBase}", "AGENTTREE_ACCESS_FILE": remoteFile}
		pty := plugin.NewPTYs(c.Sessions, c.Engine, c.Self)
		pty.DataDir = c.DataDir
		pty.Access = access.NewConsumer(c.DataDir, c.Self, c.Store)
		consumers[c.Self] = pty.Access
		go pty.Access.Run(ctx)
		runtime, err := pty.Runtime(manifest, agent, "")
		if err != nil {
			return err
		}
		return c.Registry.Register(agent.Type, runtime)
	}
	defer func() { testSetup = nil }()
	a, b, _, _ := pair(t)
	consumers["nA"].SetOrigin(a.url)
	consumers["nB"].SetOrigin(b.url)
	eventually(t, "A sees B", func() bool { return stateOf(a.machines(), "nB") == "online" })
	if status, _ := a.do("PATCH", "/api/v1/m/nB/access/settings", `{"allowAccess":"off","folders":[]}`); status != 403 {
		t.Fatalf("forwarded settings: %d", status)
	}
	status, raw := b.do("POST", "/api/v1/local/nodes", `{"type":"test.engine","title":"Engine"}`)
	engine := createdID(t, status, raw)
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]any{"type": "workspace", "title": "Workspace", "fields": map[string]any{"path": dir}, "inputs": map[string]any{"host": []graph.Ref{{Machine: "nA", Node: "computer", Port: "host"}}}})
	status, raw = a.do("POST", "/api/v1/local/nodes", string(body))
	workspace := createdID(t, status, raw)
	body, _ = json.Marshal(map[string]any{"type": "claude-code.agent", "title": "Agent", "fields": map[string]any{"model": "remote-model"}, "inputs": map[string]any{
		"host": []graph.Ref{{Machine: "nA", Node: "computer", Port: "host"}}, "workspace": []graph.Ref{{Machine: "nA", Node: workspace, Port: "workspace"}}, "llm": []graph.Ref{{Machine: "nB", Node: engine, Port: "llm"}},
		"access": []graph.Ref{{Machine: "nB", Node: "computer", Port: "access"}, {Machine: "nA", Node: "computer", Port: "access"}},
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	for !strings.Contains(out.String(), "MODEL:remote-model") || !strings.Contains(out.String(), "MESSAGE:remote-message") || strings.Count(out.String(), `ACCESS:"remote-access-file"`) < 2 || !strings.Contains(out.String(), "COMMAND:completed-after-30-seconds") {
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
	configs, err := filepath.Glob(filepath.Join(a.dir, "mcp-*.json"))
	if err != nil || len(configs) != 1 {
		t.Fatal("expected one session MCP config")
	}
	config, err := os.ReadFile(configs[0])
	if err != nil || strings.Contains(string(config), b.token) || strings.Contains(string(config), a.token) {
		t.Fatal("MCP config exposes a daemon credential")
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
	eventually(t, "session MCP config removed", func() bool { matches, _ := filepath.Glob(filepath.Join(a.dir, "mcp-*.json")); return len(matches) == 0 })
	var grants []struct {
		Token string `json:"token"`
	}
	stored, err := os.ReadFile(filepath.Join(b.dir, "access.json"))
	if err != nil || json.Unmarshal(stored, &grants) != nil || len(grants) != 1 {
		t.Fatalf("grants: %v", err)
	}
	status, raw = a.do("PATCH", "/api/v1/local/nodes/"+agent, `{"inputs":{"access":[]}}`)
	if status != 200 {
		t.Fatalf("remove wire: %d %s", status, raw)
	}
	eventually(t, "provider grant revoked", func() bool {
		status, _ := b.do("POST", "/api/v1/local/mcp/"+grants[0].Token, `{}`)
		return status == 404
	})
}
