# Access Screen Tools Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add `screen_capture` and `screen_input` MCP tools to a computer's access server so an agent can see and drive that computer's desktop.

**Architecture:** `internal/screen` gains `Screenshot` and `Perform` on its `Manager`, reusing the existing frame capturer and the control-lease input path. `internal/access` gains an injected `Screen` dependency and registers the two tools. `internal/daemon` wires `screens` into `accessTools`.

**Tech Stack:** Go 1.27, `github.com/modelcontextprotocol/go-sdk v1.7.0` (`mcp.ImageContent{Data: rawJPEG, MIMEType: "image/jpeg"}`), standard library `image`, `image/jpeg`.

**Spec:** `docs/superpowers/specs/2026-12-01-access-screen-tools-design.md`

## Global Constraints

- All code, comments, strings and test names in English.
- Do not commit. The user commits; leave changes in the working tree on branch `fix/refresh-path-on-lookup`.
- No new module dependencies (no `golang.org/x/image`).
- Screenshot longest edge: `1280` px, never upscaled. Constant name: `ScreenshotMaxEdge = 1280` in `internal/screen`.
- `type` text limit: 8 KiB (existing `maxTextBytes`). Key codes: existing `keyWhitelist`.
- Permissions: both tools require access `Mode == "on"`; capture requires screen view allowed; input requires screen control allowed. Reuse existing switches only.
- Error copy (exact):
  - `"Screen tools are not available on this computer."`
  - `"Allow access does not permit this tool."` (existing)
  - `"Screen view is disabled on this computer."`
  - `"Screen control is disabled on this computer."` (existing message from `handleAcquire`)
  - `"Someone else is controlling this screen."`
  - `"The screen size changed. Take a new screenshot."`
  - `"Take a screenshot first."`
- Run `gofmt`, `go vet` on touched packages, and `go test -race` on touched packages; finish with `go test ./...`.

## Review Focus

- Coordinates on the right/bottom edge (x == width) or negative: rejected with a clear error, never clamped silently.
- `screen_input` before any `screen_capture` on a fresh daemon: returns `"Take a screenshot first."` instead of sending wrong coordinates.
- A person holds canvas control: agent gets the busy error and the person's lease is untouched.
- Context cancelled (grant revoked) mid-`Perform`: lease is released, held keys/buttons released.
- `key` with a modifier combo: releases happen in reverse order even when a later key fails validation (validate all codes before sending any event).

---

### Task 1: `Manager.Screenshot`

**Files:**
- Create: `internal/screen/screenshot.go`
- Test: `internal/screen/screenshot_test.go`

**Interfaces:**
- Produces: `const ScreenshotMaxEdge = 1280`; `func (m *Manager) Screenshot(ctx context.Context, maxEdge int) (jpegData []byte, width, height int, err error)` — `width/height` are the returned image's size; also calls `m.SetDesktopSize(physicalW, physicalH)`.
- Produces: `var ErrScreenViewDisabled = errors.New("Screen view is disabled on this computer.")`

- [ ] **Step 1: Write failing tests** in `screenshot_test.go`, using `m.SetNative(fakeCapture, nil)` where `fakeCapture` yields one `Frame` whose JPEG is a solid 1920x1080 image (encode with `image/jpeg`):
  - `TestScreenshotScalesToMaxEdge`: returns width 1280, height 720; decoded JPEG bounds are 1280x720; `m.currentSize()` == (1920, 1080).
  - `TestScreenshotDoesNotUpscale`: 800x600 frame → 800x600.
  - `TestScreenshotRespectsViewSwitch`: after `m.SetAllowed(false)`, error `errors.Is(err, ErrScreenViewDisabled)`.
  - `TestScreenshotUnsupported`: `New(ctx, dir, false, nil)` → `errors.Is(err, ErrUnavailable)`.
- [ ] **Step 2: Run** `go test ./internal/screen/ -run Screenshot` — expect build failure.
- [ ] **Step 3: Implement.** Check `supported` (else `ErrUnavailable`) and `allowed` (else `ErrScreenViewDisabled`) under `m.mu`; read `m.captureFrames` (fall back to wrapping `m.capture` via existing `wrapByteCapturer` if nil). Start it with a child context, take the first frame, cancel and drain. Decode JPEG, scale with existing `scaleDimensions`, resample with a nearest-neighbour loop into `*image.RGBA` (skip when no scaling needed and re-use the original bytes), encode with `jpeg.Options{Quality: 80}`.
- [ ] **Step 4: Run** `go test -race ./internal/screen/` — PASS.

### Task 2: `Manager.Perform`

**Files:**
- Create: `internal/screen/perform.go`
- Modify: `internal/screen/control.go` (add `actionFlush` kind; `controlAction.done chan struct{}`; `executeAction` closes `done` for `actionFlush` and returns true)
- Test: `internal/screen/perform_test.go`

**Interfaces:**
- Consumes: `ScreenshotMaxEdge`, `currentSize()`, `scaleDimensions`, `OpenControl`, `HandleJSON`, `handleInput`, `Messages()`.
- Produces:
  ```go
  type Action struct {
      Kind   string   `json:"action"` // click, double_click, move, drag, scroll, key, type
      X      int      `json:"x"`
      Y      int      `json:"y"`
      X2     int      `json:"x2"`
      Y2     int      `json:"y2"`
      Button string   `json:"button,omitempty"` // left (default), right, middle
      DY     int      `json:"dy,omitempty"`     // scroll notches, positive = down
      Keys   []string `json:"keys,omitempty"`
      Text   string   `json:"text,omitempty"`
  }
  func (m *Manager) Perform(ctx context.Context, a Action, maxEdge int) error
  var ErrControlBusy = errors.New("Someone else is controlling this screen.")
  var ErrStaleScreen = errors.New("The screen size changed. Take a new screenshot.")
  var ErrNoScreenshot = errors.New("Take a screenshot first.")
  ```
- Mapping (exact): physical `(W,H) = currentSize()` (zero → `ErrNoScreenshot`); `(sw,sh) = scaleDimensions(W,H,maxEdge)`; valid pixels `0 <= x < sw`, `0 <= y < sh`; normalized `x/sw`, `y/sh`; pointer/wheel `Input.Width/Height = W/H`. Buttons: left 0, middle 1, right 2. Scroll: `Input{Type:"wheel", DY: float64(dy)*120}`.
- Event sequences: click = move, down, up; double_click = click twice; drag = move(x,y), down 0, move(x2,y2), up 0; key = all downs in order then ups in reverse; type = one `text` input.

- [ ] **Step 1: Write failing tests** in `perform_test.go` (pattern: `New(ctx, t.TempDir(), true, Capture)`, `UpdateSettings(AllowScreenControl: true)`, `SetNative(nil, func() (DesktopSession, error) { return d, nil })` with `newFakeDesktop()`, `m.SetDesktopSize(1920, 1080)`):
  - `TestPerformClickMapsScreenshotPixels`: `Perform(ctx, Action{Kind:"click", X:640, Y:360}, 1280)` → fake desktop inputs are pointer move/down/up with `X==0.5`, `Y==0.5`, `Button==0`, `Width==1920`.
  - `TestPerformKeyComboReleasesInReverse`: keys `["ControlLeft","KeyC"]` → down ControlLeft, down KeyC, up KeyC, up ControlLeft.
  - `TestPerformRejectsUnknownKeyBeforeSending`: keys `["ControlLeft","Nope"]` → error, zero inputs applied.
  - `TestPerformDragAndScroll`: drag order as above; scroll `dy:3` gives one wheel input with `DY==360`.
  - `TestPerformRejectsOutOfRange`: x == 1280 → error, zero inputs.
  - `TestPerformNeedsScreenshot`: no `SetDesktopSize` → `ErrNoScreenshot`.
  - `TestPerformBusyWhenSomeoneControls`: another `OpenControl` session acquires first → `ErrControlBusy`; the other session still holds control.
  - `TestPerformControlDisabled`: control switch off → error message `"Screen control is disabled on this computer."`.
  - `TestPerformReleasesLease`: after success, `d.releases >= 1` and a new session can acquire immediately.
- [ ] **Step 2: Run** `go test ./internal/screen/ -run Perform` — expect build failure.
- [ ] **Step 3: Implement.** Validate the whole action and build `[]Input` first (run `ValidateInput` on each). Then `OpenControl(ctx)`, `defer s.Close()`; send `{"type":"acquire"}`; read `Messages()` until a `control` message (`granted` → continue, `busy` → `ErrControlBusy`, `released` after an `error` → that error's message) or an `error` message, honouring `ctx` and a 5 s timeout. Send each input through `s.handleInput`, then enqueue `controlAction{kind: actionFlush, done: ch}` on the lease and wait for `ch`/ctx. Afterwards drain pending messages: `stale_size` → `ErrStaleScreen`, other `error` → `errors.New(msg.Message)`. Always send `{"type":"release"}` before returning.
- [ ] **Step 4: Run** `go test -race ./internal/screen/` — PASS (existing control tests must still pass).

### Task 3: Access tools and daemon wiring

**Files:**
- Create: `internal/access/screen_tools.go`
- Modify: `internal/access/access.go` (call `m.addScreenTools(s)` in `New`; add field `screen ScreenTools` guarded by `m.mu` and setter)
- Modify: `internal/daemon/daemon.go` (after `screens` is created: `accessTools.SetScreen(screens)`)
- Test: `internal/access/screen_tools_test.go`

**Interfaces:**
- Consumes: `screen.Action`, `screen.ScreenshotMaxEdge`, `(*screen.Manager).Screenshot`, `(*screen.Manager).Perform`.
- Produces:
  ```go
  type ScreenTools interface {
      Screenshot(ctx context.Context, maxEdge int) ([]byte, int, int, error)
      Perform(ctx context.Context, a screen.Action, maxEdge int) error
  }
  func (m *Manager) SetScreen(s ScreenTools)
  ```
- Tool schemas: `screen_capture` takes `{}`; `screen_input` properties `action` (enum of the 7 kinds, required), `x`,`y`,`x2`,`y2`,`dy` (integer), `button` (enum left/right/middle), `keys` (array of string, 1–8 items), `text` (string, maxLength 8192); `additionalProperties: false`. Descriptions tell the agent coordinates are pixels in the latest `screen_capture` image.
- Results: capture → `[]mcp.Content{&mcp.ImageContent{Data: jpeg, MIMEType: "image/jpeg"}, &mcp.TextContent{Text: {"width":W,"height":H}}}`; input → text `{"ok":true}`. Both use the same grant-context cancellation as the existing tools.

- [ ] **Step 1: Write failing tests** with a fake `ScreenTools` recording calls:
  - `TestScreenToolsRequireAccessOn`: Mode `folders` and `off` → `"Allow access does not permit this tool."` for both tools; fake not called.
  - `TestScreenToolsUnavailableWithoutScreen`: no `SetScreen` → `"Screen tools are not available on this computer."`.
  - `TestScreenCaptureReturnsImage`: result has `*mcp.ImageContent` with fake bytes and text `{"width":1280,"height":720}`; fake received `maxEdge == screen.ScreenshotMaxEdge`.
  - `TestScreenInputPassesAction`: `{action:"click",x:10,y:20,button:"right"}` reaches fake as `screen.Action{Kind:"click",X:10,Y:20,Button:"right"}`.
  - Call tools through a real in-process MCP client (`mcp.NewClient` + `mcp.NewInMemoryTransports`) against the server built in `New`, or through a package-level helper the implementer extracts; either is fine as long as the tool handler path is exercised.
- [ ] **Step 2: Run** `go test ./internal/access/ -run Screen` — FAIL.
- [ ] **Step 3: Implement** `screen_tools.go` and the `access.go`/`daemon.go` wiring.
- [ ] **Step 4: Run** `go test -race ./internal/access/ ./internal/daemon/` then `go test ./...` — PASS; `go vet` clean; `GOOS=linux go build ./...` succeeds.

### Task 4: Build and verify on luis_2 (controller, not a subagent)

- [ ] Build the bundled exe as before (`internal/ffmpeg/payload/windows-amd64.zip` from the local cache, `go build -tags ffmpeg_bundle -trimpath -ldflags "-s -w -X main.version=dev"`), copy to `C:\Users\wluis\Downloads\agenttree-new.exe`.
- [ ] User installs on luis_2; Claude restarts its session once to pick up the new MCP URL (last time it changes).
- [ ] Verify: restart luis_2 AgentTree again and `command_run` still works (stable tunnel ID); `screen_capture` returns an image; a `screen_input` click visibly changes the next capture; LM Studio node loads a model by modelKey.
