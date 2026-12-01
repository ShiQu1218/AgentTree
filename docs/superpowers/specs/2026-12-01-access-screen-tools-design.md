# Access screen tools: let an agent see and control a computer

Date: 2026-12-01
Status: draft for review

## Goal

An agent connected to a computer's **access** output (the MCP server behind
`files_*` and `command_run`) can take a screenshot of that computer and drive
its mouse and keyboard, so it can operate GUI apps (for example LM Studio) on a
remote machine such as `luis_2`.

Success: from a Claude Code session wired to `luis_2`'s access, the agent calls
`screen_capture`, sees the desktop, clicks a button with `screen_input`, and a
second `screen_capture` shows the result.

## Decisions already made

- Permissions reuse the existing switches; there is no AI-only switch.
  - Both tools need **Allow access = on** (same rule as `command_run`).
  - `screen_capture` needs **Allow screen view**.
  - `screen_input` needs **Allow screen control**.
- Input goes through the existing control lease. If a person is controlling the
  screen from the canvas, the agent gets a "busy" error and never takes over.
- Out of scope: clipboard tools, multi-monitor selection, macOS/Linux (screen
  capture is Windows-only today; the tools report "unavailable" elsewhere).

## Tools

### `screen_capture`

Arguments: none.

Returns two MCP content items:

1. An image (`image/jpeg`) of the primary monitor, cursor included, scaled so
   the longest edge is at most 1280 px (never upscaled).
2. Text JSON `{"width": W, "height": H}`: the size of that image. All
   `screen_input` coordinates use this pixel space.

### `screen_input`

Arguments (`action` required; other fields per action):

| action | fields | effect |
|---|---|---|
| `click` | `x`, `y`, `button` (`left`/`right`/`middle`, default `left`) | move, press, release |
| `double_click` | `x`, `y` | two left clicks |
| `move` | `x`, `y` | move only |
| `drag` | `x`, `y`, `x2`, `y2` | left press at (x,y), move to (x2,y2), release |
| `scroll` | `x`, `y`, `dy` (notches; positive = down) | wheel at (x,y) |
| `key` | `keys`: array of key codes, e.g. `["ControlLeft","KeyC"]` | press in order, release in reverse |
| `type` | `text` (max 8 KiB) | types Unicode text |

Key codes are the browser `KeyboardEvent.code` names already whitelisted in
`internal/screen/native.go`. Coordinates outside the screenshot are rejected.
Returns text `{"ok": true}` once every event has been applied.

## Design

### `internal/screen` (owner of capture and input)

New methods on `Manager`:

- `Screenshot(ctx, maxEdge int) (jpeg []byte, width, height int, err error)`
  - Fails with a clear error unless the platform is supported and screen view is
    allowed.
  - Captures one frame with the existing frame capturer, calls
    `SetDesktopSize` with the physical size, and re-encodes a scaled JPEG
    (existing `scaleDimensions`; standard-library scaling and `image/jpeg`).
- `Perform(ctx, action Action, maxEdge int) error`
  - `Action` is the table above as a Go struct.
  - Maps screenshot pixels to the normalized [0,1] coordinates the control
    protocol uses: `x / scaledWidth`, where the scaled size comes from the
    current desktop size and `maxEdge` (no stored per-agent state).
  - Opens a `ControlSession`, acquires the lease, sends the events through the
    same validated `handleInput` path the canvas uses, waits until the lease
    has applied them all, then releases. Release already lets go of any held
    keys or buttons.
  - Errors map to plain messages: control disabled, busy (someone else
    controls), desktop size changed (take a new screenshot), unavailable.

### `internal/access` (MCP surface)

- `Manager` gains a small injected dependency:
  `Screen interface { Screenshot(...); Perform(...) }`, set by the daemon. When
  nil (tests, unsupported builds) the tools return "Screen tools are not
  available on this computer."
- `screen_capture` and `screen_input` are registered next to the existing five
  tools, go through the same grant and revocation checks, and check Allow access
  = on before calling `Screen`.

### `internal/daemon`

Sets `accessTools.Screen = screens` after both are created.

## Data flow

```
agent (luis) --MCP--> luis daemon /t/<id> --peer tunnel--> luis_2 daemon
  /api/v1/local/mcp/<grant> -> access.Manager -> screen.Manager
    screen_capture -> one-frame capture -> scaled JPEG -> MCP image
    screen_input   -> control lease -> SendInput -> release
```

## Error handling

| situation | result |
|---|---|
| Allow access not on | "Allow access does not permit this tool." |
| screen view / control switched off | the matching "disabled" message |
| person controlling from canvas | "Someone else is controlling this screen." |
| desktop resolution changed since the screenshot | "The screen size changed. Take a new screenshot." |
| grant revoked mid-action | action cancelled, lease released |

## Testing

- `internal/screen`: fake capturer and fake desktop
  - screenshot scaling and size reporting; view-disabled error
  - pixel-to-normalized mapping (e.g. (640,360) on a 1280x720 image of a
    1920x1080 desktop gives (0.5, 0.5))
  - click, drag, scroll and key-combination event order; keys released in
    reverse order
  - busy when another session holds the lease; control-disabled error; lease
    released after each action
- `internal/access`: tool gating by Allow access mode, missing `Screen`,
  argument validation, image content returned
- Manual: on `luis_2`, capture, click something visible, and capture again.
