# AgentTree Design

- **Status:** Awaiting user review
- **Date:** 2026-11-10
- **Predecessor:** RaspAgent (`D:\Develop\Raspberry Agent`). AgentTree is a new project that ports proven RaspAgent code. RaspAgent stays unchanged.
- **License:** GPL-3.0, because ported RaspAgent code is GPL-3.0.

## 1. Goal

A node canvas, in the style of ComfyUI, that wires together several computers and the inference engines, agents and interfaces running on them. Every computer runs the same program. Computers find each other through Tailscale. New node types arrive as plugins.

The canvas is a **wiring diagram, not a workflow**. A wire means "this node may use that node". Wiring takes effect immediately. There is no Run button and no execution queue.

### Success criteria

1. On a new computer already signed in to Tailscale, one command installs AgentTree, and the computer appears on every other computer's canvas with no pairing step.
2. Example 1 works: Claude Code on computer A, opened in a terminal node, uses a model served by an engine on B or C. An agent on C with its own terminal stays usable while A is switched off.
3. Example 2 works: Claude Code on A reads and edits files and runs commands on B through an `access` wire.
4. A new engine or a new CLI agent is added by writing one YAML file, with no change to the core.
5. A plugin with its own backend program and its own UI adds a node type the core has never heard of.

### Assumptions

- One human user. All computers belong to the same Tailscale account.
- Supported systems: Windows x64, Linux x64 and arm64 (including Raspberry Pi).
- The program runs only while a user is signed in. A computer with no signed-in user is offline.

## 2. Non-goals

- Executable workflows (data flowing through nodes on Run)
- Access without Tailscale, multiple human users, per-user permissions
- Operation before sign-in, Wake-on-LAN, remote shutdown
- A phone-first interface. The canvas works in a phone browser but is designed for a desktop.
- A custom chat interface. The interface to an agent is its own terminal UI.
- Remote keyboard and mouse control. The screen node is view-only.
- macOS
- A plugin marketplace, plugin signing, automatic plugin updates

Not ported from RaspAgent: the Pi hub role, the phone website, pairing codes, the approval and audit flow, the ACP chat client, HDMI capture, SQLite.

## 3. Concepts

| Term | Meaning |
|---|---|
| **Daemon** | The single `agenttree` program running on each computer |
| **Machine** | One computer, identified by its Tailscale stable node ID |
| **Node** | One box on the canvas. It has a type, fields, input ports and output ports |
| **Owner** | The machine that stores and runs a node |
| **Wire** | A connection from one output port to one input port of the same port type |
| **Offer** | The JSON value an output port currently publishes |
| **Plugin** | A folder that defines one or more node types |

### No master

Every daemon stores only the nodes it owns. The canvas shows the union of the nodes of all reachable daemons. The computer the user sits at plays the "master" role only in the sense that its browser is open. A daemon keeps its nodes running when every other daemon is offline.

### Ownership

- A node with a `host` input is owned by the machine wired to that input. Rewiring `host` to another machine moves the node: the new owner creates it, then the old owner deletes it.
- A node with no `host` input (terminal, status view) is owned by the machine that owns the node wired to its first input. Until it is wired, it is owned by the machine whose canvas created it, and it moves when first wired.
- Each daemon owns exactly one Computer node, created automatically, which cannot be deleted.

### Wire direction

Every wire runs from the provider (output port, right side) to the user (input port, left side).

## 4. Port types

| Type | From → to | Offer | Meaning |
|---|---|---|---|
| `host` | Computer → any hosted node | `{machine}` | The node runs on this computer |
| `llm` | Engine → agent | `{apiBase, model, state}` | The agent may use this engine's loaded model |
| `workspace` | Workspace → agent | `{machine, path}` | The agent's working folder |
| `access` | Computer → agent | `{machine, mcpUrl}` | The agent gets file and command tools for this computer |
| `session` | Agent → terminal | `{machine, sessionId}` | The terminal shows this agent's terminal session |
| `status` | Any node → status view | `{rows: [{label, value}]}` | Key and value pairs to display |
| `screen` | Computer → screen view | `{machine, streamId}` | View-only picture of this computer's screen |

A plugin may declare new port types. A wire connects only ports of equal type. An input port declares whether it accepts one wire or many. A wire that would create a cycle is rejected.

Using an engine and accessing files are separate wires on purpose: permission to use a GPU must not imply a shell on that computer.

### The two examples

```text
Example 1
A --host--> Workspace(C:\Downloads) --workspace--+
A --host--> Claude Code <------------------------+--session--> Terminal
A --screen-> Screen view        ^   ^
B --host--> LM Studio ---llm----+   |
B --host--> Load                    |
C --host--> Strata ------llm--------+
              |--llm--> OpenCode (host C) --session--> Terminal
              `--status--> Status view

Example 2
B --access--> Claude Code (host A) --session--> Terminal
```

## 5. Resolution

Resolution is the only "execution" in the system.

1. A node's inputs are its fields plus the offers arriving on its input ports.
2. When any input changes, the owner daemon asks the node's plugin to **resolve**: given fields and input offers, return output offers and a status (`ok`, `starting`, `error` with a message, or `offline-input`).
3. New output offers propagate to downstream nodes, which resolve in turn.
4. A plugin may also push new offers or status at any time, for example when a model finishes loading.

Across machines, the user's daemon subscribes to the provider's daemon over an event stream (Server-Sent Events; WebSockets are used only for terminals and screens). When the provider is unreachable, the offer becomes `null` and the downstream node reports `offline-input`.

### Tunnels

A plugin marks a loopback URL in an offer as `{"$tunnel": "http://127.0.0.1:1234/v1"}`. The core replaces it before delivery:

- to a node on the same machine: the plain URL
- to a node on another machine: a loopback URL on the user's daemon, which forwards over Tailscale to the provider's daemon and on to the plain URL

Tunnels carry HTTP, including streamed responses and WebSocket upgrades. Each tunnel has an unguessable ID and exists only while its wire exists. Engines stay bound to loopback and are never opened to the LAN. Plugin authors never handle networking.

## 6. Daemon

One Go binary with the React canvas embedded through `go:embed`.

| Part | Responsibility |
|---|---|
| **Mesh** | Find peers through the Tailscale CLI, probe them on the AgentTree port, keep an event stream to each while a canvas is open |
| **Store** | Owned nodes in `nodes.json`, settings in `settings.json`, written atomically (temporary file, then rename) |
| **Resolver** | Section 5 |
| **Plugin host** | Load manifests, run plugin backends, serve plugin UI files |
| **Services** | Process control, terminal sessions, tunnels, metrics. Used by plugins. |
| **API** | REST and WebSocket for the canvas, and for peers |

Data folder: `%APPDATA%\AgentTree` on Windows, `~/.config/agenttree` on Linux.

### Network and authentication

- The daemon listens on the machine's Tailscale address and on loopback, default port 7717. It never listens on a LAN address. It rebinds when the Tailscale address changes.
- **Requests from the tailnet:** the daemon asks the Tailscale local API who the caller is and accepts only callers owned by the same Tailscale user as itself. This replaces pairing codes.
- **Requests from loopback:** require a secret token stored in a file only the user can read. `agenttree open` opens the browser with that token, which becomes a cookie. This stops other local accounts from using the API.
- **Browser checks:** every request must carry an expected `Host`, and every state-changing request an expected `Origin`. This blocks DNS rebinding and cross-site requests.
- The browser talks only to the daemon it opened. That daemon forwards requests for other machines' nodes to their owners.
- Tailscale is required. With Tailscale down, the daemon serves only its own nodes on loopback.

### Canvas

React, React Flow for the graph, xterm.js for terminals.

- Node positions are stored with each node, so every browser sees the same layout.
- Edits go to the owner and are broadcast to all open canvases. Two simultaneous edits of the same node: the last write wins.
- Nodes of an unreachable machine are drawn greyed out from the last known copy and cannot be edited.
- English and Traditional Chinese.

## 7. Plugins

A plugin is a folder in `<data>/plugins/<name>/`:

```text
lmstudio/
  plugin.yaml     required
  backend/        optional program
  ui/             optional web files
```

### Manifest

```yaml
name: lmstudio
version: 0.1.0
nodes:
  - type: lmstudio.engine
    title: LM Studio
    inputs:
      - {name: host, type: host}
    outputs:
      - {name: llm, type: llm}
      - {name: status, type: status}
    fields:
      - {name: enabled, widget: toggle, default: false}
      - {name: model, widget: select, options: {call: models}}
      - {name: context, widget: number, default: 64000}
    process:                       # declarative backend, see below
      start: lms server start
      stop: lms server stop
      health: http://127.0.0.1:1234/v1/models
      models: lms ls --json
      load: lms load {field.model} --context-length {field.context} -y
      offer:
        llm: {apiBase: {$tunnel: "http://127.0.0.1:1234/v1"}, model: "{field.model}"}
```

### Three levels of plugin

| Level | Contains | Suits |
|---|---|---|
| **Declarative** | `plugin.yaml` with a `process:` or `pty:` block | An engine started by a command; a CLI agent |
| **Backend** | Plus a program named in `backend.command` | Anything needing its own logic |
| **Custom UI** | Plus `ui/index.html` | A node whose face is not a form |

Declarative blocks are run by a generic backend inside the core. Placeholders are `{field.<name>}` and `{input.<port>.<key>}`. An unknown placeholder is rejected when the plugin loads, naming the placeholder.

- `process:` starts and stops a long-running program, polls a health URL, lists and loads models, and publishes offers.
- `pty:` starts a program in a terminal session with a working folder, environment variables and arguments built from input offers, and publishes a `session` offer.

### Backend protocol

JSON-RPC 2.0 over the backend's standard input and output, one JSON object per line. One backend process per plugin per machine, started on first use and restarted with backoff after a crash, after which its nodes resolve again.

| Direction | Method | Purpose |
|---|---|---|
| Core → plugin | `node.resolve` | Fields and input offers in, output offers and status out |
| Core → plugin | `node.call` | A named action from the UI, such as listing options for a select |
| Core → plugin | `node.remove` | Stop everything belonging to a node |
| Plugin → core | `host.process.start`, `host.process.stop` | Run a program as a tracked process tree |
| Plugin → core | `host.pty.open`, `host.pty.close` | Open a terminal session |
| Plugin → core | `host.emit` | Push new offers or status for a node |
| Plugin → core | `host.log` | Write to the node's log, shown on the canvas |

Built-in node types use the same interface, implemented in Go inside the core.

### Node UI

By default a node's face is built from its `fields` using built-in widgets: `text`, `number`, `select`, `toggle`, `path`, plus the display widgets `gauge`, `rows`, `terminal`, `image`.

A plugin with `ui/index.html` is shown in an iframe with `sandbox="allow-scripts"` and no access to the canvas page or the API token. It exchanges messages with the canvas: it receives fields, status and offers, and it sends field changes and `node.call` requests.

### Installing

- On the canvas, paste a git URL. The daemon clones it at a pinned commit. This needs `git` on the machine.
- "Install on all computers" asks each peer to clone the same URL at the same commit.
- A node whose plugin is missing on its owner is shown as "plugin missing" with an install button.
- Updating is manual, per plugin.

Shortcut taken: git is the only install source. Add zip download if requiring git proves a barrier.

## 8. Built-in nodes

| Node | Ports | Behavior |
|---|---|---|
| **Computer** | out: `host`, `access`, `screen` | One per daemon. Shows name, system, online state |
| **Load** | in: `host` | CPU, memory, GPU, VRAM, refreshed every second while a canvas is watching |
| **Workspace** | in: `host`; out: `workspace` | A folder path chosen with a folder browser |
| **Terminal** | in: `session` | An xterm.js view of a session |
| **Status view** | in: `status` | Shows the rows it receives |
| **Screen view** | in: `screen` | View-only screen picture |

Shipped plugins, all declarative: LM Studio, Strata, Claude Code, OpenCode.

### Engines

An engine node has an on/off toggle, a model select and a context length. Turning it on starts the server and loads the chosen model. Its `llm` offer names that one model. Its `status` offer reports model, state, speed and queue length when the server exposes them. Changing the model while agents are using the engine asks for confirmation.

### Agents and terminal sessions

- An agent node has a model select listing the agent's own default and the model of every wired `llm` offer.
- The session starts when the user presses Start on the agent node or opens a wired terminal. It keeps running when every browser closes.
- Several terminals and browsers may watch one session. The daemon keeps a bounded scrollback so a returning viewer catches up. Scrollback is not written to disk.
- A change to fields or wires that needs a restart (model, workspace, access) shows "restart to apply" and never restarts a running session by itself.
- A workspace must be on the agent's own machine. A workspace wire from another machine is rejected with that reason.
- With a local model, the Claude Code plugin sets `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN` and `ANTHROPIC_MODEL` from the `llm` offer.

### Access

- Each daemon runs an MCP server (Streamable HTTP) with `files_list`, `files_read`, `files_write`, `files_delete` and `command_run`, ported from RaspAgent.
- Creating an `access` wire makes the target daemon mint a token for that wire. The agent reaches the server through a tunnel. Removing the wire revokes the token.
- The agent plugin registers the MCP server with its agent, for Claude Code through `--mcp-config`.
- Commands run as the signed-in user, with a 120-second default timeout and output capped at 1 MiB.
- Each machine has a local setting **Allow access**: `on` (default), `folders only` (file tools limited to listed folders, no commands) or `off`. It can be changed only on that machine's own loopback canvas.
- Paths are canonicalized. With `folders only`, traversal and links resolving outside a listed folder are rejected.

### Screen

View-only JPEG frames over a WebSocket, about 5 per second, sent only while a screen view is open. Windows first. Linux support depends on spike S5.

## 9. Security model

Devices signed in to the same Tailscale account are trusted to view and edit the canvas. Each computer's **Allow access** setting limits access-wire tools and permits remote terminal attachment only when **On**. **Allow remote plugin install** defaults to off and independently controls remote plugin installation and removal. These execution settings can be changed only from that computer's authenticated loopback canvas; forwarded requests cannot change them.

Computers listed in a computer's `cloudflare.json` are trusted in the same way when they connect through Cloudflare. Cloudflare Access authenticates each one by its own service token, and the daemon accepts only a token Access signed for a listed peer. Cloudflare can read this traffic. See [Connecting computers through Cloudflare](../../cloudflare.md).

- Plugins run third-party code with the user's rights. The install dialog states this and shows the source URL and commit.
- Agents decide for themselves when to ask for permission. AgentTree adds no approval layer.
- Secret field values are stored in a file only the user can read, are never included in offers sent to other machines unless the plugin places them there, and are hidden on the canvas after saving.

## 10. Failure behavior

| Failure | User sees | System behavior |
|---|---|---|
| Peer goes offline | Its nodes greyed out; dependent nodes `offline-input` | Reconnect with backoff; running local processes continue |
| Tailscale down | Only this machine's nodes | Serve loopback only |
| Plugin backend crashes | Node status `error` with the last log lines | Restart with backoff, resolve again |
| Engine fails to start or load | Error and recent output on the node | No automatic retry |
| Agent program missing | The command that failed and how to install it | No session is created |
| Plugin missing on owner | "Plugin missing" with an install button | Node kept, not run |
| Daemons on incompatible versions | Which machine must update | Refuse the peer connection |
| Store write fails | Clear error | Reject the edit; keep the previous file |

## 11. Installation

One command per machine, after Tailscale is signed in:

- Windows: a PowerShell one-liner downloads `agenttree.exe`, checks its checksum, runs `agenttree install`.
- Linux: a shell one-liner does the same.

`agenttree install` registers start at sign-in (a per-user Run registry entry on Windows, a systemd user unit on Linux), starts the daemon and opens the canvas. No administrator rights are needed. `agenttree uninstall` reverses it. Updating is done by running the install command again; a dedicated `agenttree update` comes after phase 1.

## 12. Code ported from RaspAgent

| RaspAgent package | Used for |
|---|---|
| `internal/agent/process` | Process trees on Windows and Unix |
| `internal/agent/winmetrics`, `internal/hub/metrics` | Load node |
| `internal/agent/session/proxy.go`, `internal/hub/modelproxy` | Tunnels |
| `internal/hub/mcpserver`, `internal/agent/winfiles` | Access tools and path checks |
| `internal/hub/engines` (templates, placeholders, validation) | Declarative `process:` backend |
| `cmd/agent/update.go` | `agenttree update` |

## 13. Verification

### Spikes

Each runs at the start of the phase that needs it. A failure returns the design to this spec.

| ID | Phase | Question | Pass condition |
|---|---|---|---|
| S1 | 1 | Can Go list tailnet peers and identify a caller through the Tailscale local API on Windows and Linux? | Peer list and caller identity on both systems |
| S2 | 2 | Does a sandboxed iframe work as the face of a React Flow node? | Renders, exchanges messages, survives pan and zoom |
| S3 | 3 | Does a streamed model response survive a two-daemon tunnel? | Tokens arrive as they are generated |
| S4 | 4 | Does a Go ConPTY library run the Claude Code terminal UI through xterm.js on Windows? | Colors, resize, and keys including Ctrl+C and Shift+Tab work |
| S5 | 6 | Which screen capture method works on Windows, and on Linux with X11 and Wayland? | 5 frames per second on Windows; Linux result decides its scope |

### Automated tests

- Unit tests with an 80% coverage target: resolver, store, placeholders, manifest validation, path checks.
- Integration tests running two or three daemons in one process with a fake Tailscale identity source: discovery, cross-machine wires, tunnels, node moves, peer loss.
- Security tests: foreign Tailscale user rejected, loopback without token rejected, wrong `Host` and `Origin` rejected, path traversal, revoked access token, **Allow access** modes.
- Plugin tests: a sample backend plugin written in a second language, and a declarative plugin with a fake engine.
- Canvas end-to-end tests for both examples using fake engine and agent plugins.

### Release checklist

On real hardware with two Windows machines and one Raspberry Pi: clean install, both examples, a machine going offline and returning, a plugin installed on all machines.

## 14. Build order

Each phase gets its own implementation plan and ends in something usable.

1. **Mesh and canvas.** Daemon, discovery, authentication, store, canvas, Computer and Load nodes, installer. Spike S1.
2. **Plugin system.** Manifest, resolver, backend protocol, built-in widgets, custom UI, git install and sync. Computer and Load, hardcoded in phase 1, move onto the plugin interface. Spike S2.
3. **Engines.** Declarative `process:` backend, tunnels, Status view, LM Studio and Strata plugins. Spike S3.
4. **Agents.** Terminal sessions, declarative `pty:` backend, Terminal and Workspace nodes, Claude Code and OpenCode plugins. Spike S4. Example 1 complete.
5. **Access.** MCP server, access wires and tokens, **Allow access** setting. Example 2 complete.
6. **Screen.** Screen capture and Screen view. Spike S5.
