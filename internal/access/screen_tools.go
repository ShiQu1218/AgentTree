package access

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ShiQu1218/AgentTree/internal/screen"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxInputKeys = 8
	maxInputText = 8192
)

var (
	errScreenUnavailable = errors.New("Screen tools are not available on this computer.")
	errAccessDenied      = errors.New("Allow access does not permit this tool.")
)

// ScreenTools is the desktop capability behind the screen_capture and screen_input tools.
type ScreenTools interface {
	Screenshot(ctx context.Context, maxEdge int) ([]byte, int, int, error)
	Perform(ctx context.Context, a screen.Action, maxEdge int) error
}

// SetScreen enables the screen tools; without it they report that the screen is unavailable.
func (m *Manager) SetScreen(s ScreenTools) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.screen = s
}

// grantContext derives a context that is cancelled when the caller's grant is revoked or policy changes.
func (m *Manager) grantContext(ctx context.Context) (context.Context, func(), error) {
	token, _ := ctx.Value(tokenKey{}).(string)
	m.mu.Lock()
	grantCtx, exists := m.contexts[token]
	m.mu.Unlock()
	if !exists {
		return nil, nil, errors.New("Access grant was revoked.")
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(grantCtx, cancel)
	return ctx, func() { stop(); cancel() }, nil
}

// screenFor returns the screen backend when Allow access is fully on.
func (m *Manager) screenFor() (ScreenTools, error) {
	if m.Settings().Mode != "on" {
		return nil, errAccessDenied
	}
	m.mu.Lock()
	s := m.screen
	m.mu.Unlock()
	if s == nil {
		return nil, errScreenUnavailable
	}
	return s, nil
}

func (m *Manager) addScreenTools(s *mcp.Server) {
	const pixels = "Coordinates are pixels in the image returned by the latest screen_capture call."
	mcp.AddTool(s, &mcp.Tool{
		Name:        "screen_capture",
		Description: "Capture this computer's screen as a JPEG image. " + pixels,
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		ctx, done, err := m.grantContext(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer done()
		screens, err := m.screenFor()
		if err != nil {
			return nil, nil, err
		}
		jpeg, width, height, err := screens.Screenshot(ctx, screen.ScreenshotMaxEdge)
		if err != nil {
			return nil, nil, err
		}
		size, _ := json.Marshal(struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		}{width, height})
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: jpeg, MIMEType: "image/jpeg"}, &mcp.TextContent{Text: string(size)}}}, nil, nil
	})
	integer := map[string]any{"type": "integer", "description": pixels + " Required for click, double_click, move, scroll and drag; x2 and y2 are the drag end point."}
	mcp.AddTool(s, &mcp.Tool{
		Name:        "screen_input",
		Description: "Control this computer's mouse and keyboard. Call screen_capture first. " + pixels,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"click", "double_click", "drag", "scroll", "move", "key", "type"}},
				"x":      integer,
				"y":      integer,
				"x2":     integer,
				"y2":     integer,
				"dy":     map[string]any{"type": "integer", "description": "Scroll notches; positive scrolls down."},
				"button": map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
				"keys":   map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": maxInputKeys},
				"text":   map[string]any{"type": "string", "maxLength": maxInputText},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a screen.Action) (*mcp.CallToolResult, any, error) {
		ctx, done, err := m.grantContext(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer done()
		screens, err := m.screenFor()
		if err != nil {
			return nil, nil, err
		}
		if err := screens.Perform(ctx, a, screen.ScreenshotMaxEdge); err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}}}, nil, nil
	})
}
