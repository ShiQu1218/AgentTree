package access

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeScreen struct {
	shots    []int
	actions  []screen.Action
	edges    []int
	jpeg     []byte
	performE error
}

func (f *fakeScreen) Screenshot(_ context.Context, maxEdge int) ([]byte, int, int, error) {
	f.shots = append(f.shots, maxEdge)
	return f.jpeg, 1280, 720, nil
}

func (f *fakeScreen) Perform(_ context.Context, a screen.Action, maxEdge int) error {
	f.actions = append(f.actions, a)
	f.edges = append(f.edges, maxEdge)
	return f.performE
}

// screenSession serves the access manager over HTTP and connects a real MCP client with a fresh grant.
func screenSession(t *testing.T, m *Manager) *mcp.ClientSession {
	t.Helper()
	token, err := m.Grant(ConsumerRef{Machine: "A", Node: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(m)
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/api/v1/local/mcp/" + token}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func callScreenTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result
}

func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	for _, c := range result.Content {
		if text, ok := c.(*mcp.TextContent); ok {
			return text.Text
		}
	}
	t.Fatal("result has no text content")
	return ""
}

func TestScreenToolsRequireAccessOn(t *testing.T) {
	for _, mode := range []string{"folders", "off"} {
		m, err := New(t.TempDir(), "B")
		if err != nil {
			t.Fatal(err)
		}
		fake := &fakeScreen{jpeg: []byte{1}}
		m.SetScreen(fake)
		settings := Settings{Mode: mode}
		if mode == "folders" {
			settings.Folders = []string{t.TempDir()}
		}
		if err := m.SetSettings(settings); err != nil {
			t.Fatal(err)
		}
		session := screenSession(t, m)
		for name, args := range map[string]map[string]any{"screen_capture": {}, "screen_input": {"action": "click", "x": 1, "y": 2}} {
			result := callScreenTool(t, session, name, args)
			if !result.IsError || resultText(t, result) != "Allow access does not permit this tool." {
				t.Errorf("mode %s tool %s: got %+v", mode, name, result)
			}
		}
		if len(fake.shots) != 0 || len(fake.actions) != 0 {
			t.Errorf("mode %s reached the screen: %v %v", mode, fake.shots, fake.actions)
		}
	}
}

func TestScreenToolsUnavailableWithoutScreen(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	session := screenSession(t, m)
	for name, args := range map[string]map[string]any{"screen_capture": {}, "screen_input": {"action": "click", "x": 1, "y": 2}} {
		result := callScreenTool(t, session, name, args)
		if !result.IsError || resultText(t, result) != "Screen tools are not available on this computer." {
			t.Errorf("tool %s: got %+v", name, result)
		}
	}
}

func TestScreenCaptureReturnsImage(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeScreen{jpeg: []byte{0xff, 0xd8, 0xff, 0xd9}}
	m.SetScreen(fake)
	result := callScreenTool(t, screenSession(t, m), "screen_capture", map[string]any{})
	if result.IsError {
		t.Fatalf("capture failed: %+v", result)
	}
	var image *mcp.ImageContent
	for _, c := range result.Content {
		if v, ok := c.(*mcp.ImageContent); ok {
			image = v
		}
	}
	if image == nil || string(image.Data) != string(fake.jpeg) || image.MIMEType != "image/jpeg" {
		t.Fatalf("image = %+v", image)
	}
	if text := resultText(t, result); text != `{"width":1280,"height":720}` {
		t.Errorf("text = %s", text)
	}
	if len(fake.shots) != 1 || fake.shots[0] != screen.ScreenshotMaxEdge {
		t.Errorf("maxEdge = %v", fake.shots)
	}
}

func TestScreenInputPassesAction(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeScreen{}
	m.SetScreen(fake)
	session := screenSession(t, m)
	result := callScreenTool(t, session, "screen_input", map[string]any{"action": "click", "x": 10, "y": 20, "button": "right"})
	if result.IsError || resultText(t, result) != `{"ok":true}` {
		t.Fatalf("input failed: %+v", result)
	}
	if len(fake.actions) != 1 || fake.edges[0] != screen.ScreenshotMaxEdge {
		t.Fatalf("actions = %+v edges = %v", fake.actions, fake.edges)
	}
	got := fake.actions[0]
	if got.Kind != "click" || got.X == nil || *got.X != 10 || got.Y == nil || *got.Y != 20 || got.Button != "right" {
		t.Fatalf("action = %+v", got)
	}
}

func TestScreenInputKeepsMissingCoordinatesUnset(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeScreen{performE: errors.New("x and y are required for this action.")}
	m.SetScreen(fake)
	result := callScreenTool(t, screenSession(t, m), "screen_input", map[string]any{"action": "click"})
	if len(fake.actions) != 1 {
		t.Fatalf("actions = %+v", fake.actions)
	}
	if a := fake.actions[0]; a.X != nil || a.Y != nil || a.X2 != nil || a.Y2 != nil {
		t.Fatalf("omitted coordinates were filled in: %+v", a)
	}
	if !result.IsError || resultText(t, result) != "x and y are required for this action." {
		t.Fatalf("got %+v", result)
	}
}

func TestScreenInputPassesThroughPerformError(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	m.SetScreen(&fakeScreen{performE: screen.ErrStaleScreen})
	result := callScreenTool(t, screenSession(t, m), "screen_input", map[string]any{"action": "move", "x": 1, "y": 1})
	if !result.IsError || resultText(t, result) != screen.ErrStaleScreen.Error() {
		t.Fatalf("got %+v", result)
	}
}

func TestScreenInputSchemaLimits(t *testing.T) {
	m, err := New(t.TempDir(), "B")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeScreen{}
	m.SetScreen(fake)
	session := screenSession(t, m)
	bad := []map[string]any{
		{"action": "key", "keys": []string{}},
		{"action": "key", "keys": []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}},
		{"action": "hover"},
		{"action": "click", "extra": 1},
	}
	for _, args := range bad {
		if result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "screen_input", Arguments: args}); err == nil && !result.IsError {
			t.Errorf("accepted %v", args)
		}
	}
	if len(fake.actions) != 0 {
		t.Errorf("invalid input reached the screen: %+v", fake.actions)
	}
	if result := callScreenTool(t, session, "screen_input", map[string]any{"action": "key", "keys": []string{"ctrl", "c"}}); result.IsError {
		t.Errorf("valid keys rejected: %+v", result)
	}
}
