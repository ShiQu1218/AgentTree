# AgentTree

[繁體中文](README.zh-TW.md)

A node canvas that wires your computers together. Every computer runs the same small program, they find each other through Tailscale, and each one appears on the others' canvas.

**What it does today:** every computer shows its live load (CPU, memory, GPU, VRAM); you can view and control a computer's screen, load local LLM engines and share them as an API, run AI agents and terminals in a workspace on any computer, and extend the canvas with [plugins](docs/plugins.md). It also works from a phone. See the [design](docs/superpowers/specs/2026-11-10-agenttree-design.md) for where it is going.

## Requirements

- Windows x64, or Linux x64 or arm64 (including Raspberry Pi)
- [Tailscale](https://tailscale.com/download) (recommended for zero-config peer discovery across devices on the same account; optional if using local-only mode or Cloudflare)
- Optional: computers that Tailscale does not reach can connect [through Cloudflare](docs/cloudflare.md) instead (configurable directly in the **Connection** dialog)

## Install

Run one command on each computer (or launch `agenttree` directly — double-clicking installs, starts the background daemon, and opens the canvas automatically). No administrator rights are needed.

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.ps1 | iex
```

Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.sh | sh
```

The script downloads the program, checks the release signature on the checksum file and then the checksum (Linux needs `openssl` 3.0 or newer for this), installs it for your user, sets it to start when you sign in, and opens the canvas. Run the same command again to update. The signed checksum file names its release, so the script and `agenttree update` refuse a release older than the one installed; to downgrade on purpose, set `AGENTTREE_ALLOW_DOWNGRADE=1` for the script or run `agenttree update --allow-downgrade`.

On Linux the program runs as a systemd user service, so it stops when you sign out. On a computer with no screen, run `loginctl enable-linger` once to keep it running.

## Use

- Launch **AgentTree** from your Start Menu / Desktop / application menu, or run `agenttree` or `agenttree open` — it auto-starts the daemon if needed and opens the canvas in your browser.
- If Tailscale isn't signed in yet during first startup, the waiting page lets you continue immediately in local mode without blocking.
- Each computer appears as a node within a few seconds of being installed.
- Click **Add node** (or click/drag any output dot) on a computer node to add nodes like **Load** or **Workspace**, or click **Quick AI Agent** when an agent plugin is installed to wire Workspace, available LLM engines, Agent, and Terminal automatically.
- To install, configure or write plugins (or to brief an agent doing it), see [docs/plugins.md](docs/plugins.md).
- Use **Enable & load model** on engines with a selected model, **Open terminal** on agents, and top-right **Connection** to view your Machine ID or configure Cloudflare tunnels graphically.
- Drag a node to move it, double-click its name to rename it, and select it and press Delete to remove it.
- A computer that is switched off stays on the canvas, greyed out, with its last known nodes.

## Phone (optional)

Open the canvas on a phone signed in to the same Tailscale account: on the computer, open **Connection** and scan the QR code under **Open on your phone**, or type the address shown there (`http://<computer>.<tailnet>.ts.net:<port>/`). On iPhone, add it to the Home Screen to open it full screen like an app. Nothing is installed on the phone.

On Android, the address is plain `http`, so Chrome's **Add to Home screen** makes an ordinary shortcut that opens in the browser, not a full-screen app; Chrome installs web apps only over HTTPS. For the same reason, low-latency screen decoding is unavailable on a phone and remote screens use the standard stream.

- **Nodes** in the toolbar lists every computer with its live load; tap a node to go to it.
- Terminals show a key bar with Esc, Tab, Ctrl+C, arrows and latching Ctrl and Alt.
- Remote screens start in **Touch: pan**, so swipes move the canvas; switch to **Touch: control** to tap and drag on the remote computer, and use **Right-click next tap** for a right-click.
- A phone is a remote device like any other: **Allow access**, screen sharing, administrator mode and Cloudflare can only be changed on that computer's own canvas.

## Administrator mode (Windows, optional)

Windows blocks remote input while an elevated window such as Task Manager or an Administrator terminal has focus. To control those windows too, turn on administrator mode on that computer:

```sh
agenttree elevate     # asks for UAC; AgentTree then runs, and starts at sign-in, with administrator rights
agenttree unelevate   # back to the default: no administrator rights
```

You can also switch it in the computer's **Sharing & access** section on that computer's own canvas; the UAC prompt appears on that computer. Peers can never turn it on. It needs a Windows account that is a member of Administrators. AgentTree replaces its start-at-sign-in entry with a scheduled task that runs in your session with your full administrator token, so your profile, data folder, Tailscale and tools stay the same, and `install`/`update` keep the mode. While it is on, the terminals and agents AgentTree starts also run as administrator.

**Security:** while administrator mode is on, treat every program you run as having administrator rights. Any program running as you can reach AgentTree's local API with the canvas token in your data folder and start an elevated terminal, and it can change the tools the elevated daemon finds on your `PATH` (such as `git`, `tailscale` and the agent CLIs). What AgentTree does protect is its own code: the elevated task, which you may start and end without a UAC prompt, runs a copy in `%ProgramFiles%\AgentTree` that only administrators may change, and the elevated daemon keeps its plugins and bundled ffmpeg there too, so replacing files in your profile does not change what runs elevated. `install` and `update` ask for UAC to refresh that copy, and turning the mode off removes the folder, including plugins installed while it was on. If you turned the mode on with an earlier version, run `agenttree update` (or `agenttree elevate` again) to move to the protected copy. UAC prompts on the secure desktop still cannot be controlled remotely.

## Uninstall

```sh
agenttree uninstall
```

This stops the program and removes it. Your canvas is kept in `%APPDATA%\AgentTree` (Windows) or `~/.config/agenttree` (Linux); delete that folder to remove it too.

## Security

Devices belonging to the same Tailscale user are trusted to view and edit the canvas. Each computer's **Allow access** setting limits access-wire tools and remote terminal attachment: **On** permits shell commands and terminals, **Folders only** permits file tools within the selected folders, and **Off** disables access-wire tools and remote terminals. **Allow remote plugin install** defaults to off and independently controls remote plugin installation and removal, because plugin backends can execute arbitrary commands. Only that computer's authenticated loopback canvas can change these settings; forwarded requests cannot. Loopback requests remain unrestricted by these remote execution settings. Trust installed plugins and local agents with the privileges of your signed-in OS user.

AgentTree is reachable only through Tailscale and from the computer itself, never from your local network or the internet. A computer accepts another only when Tailscale confirms both belong to the same account, so every device signed in to your Tailscale account can view and change your canvas. Read the [security model](docs/superpowers/specs/2026-11-10-agenttree-design.md#9-security-model) before installing on a shared account.

If you set up [Cloudflare](docs/cloudflare.md), the computers you list there are trusted like Tailscale devices, and Cloudflare can read the traffic it carries. Without `cloudflare.json` nothing is reachable through Cloudflare.

## Build from source

Needs Go 1.27 and Node.js 24.

```sh
cd web && npm ci && npm run build && cd ..
go build -o agenttree ./cmd/agenttree
```

Tests: `go test -race ./...`, and in `web/`: `npm test` and `npx playwright test`.

## License

[GPL-3.0](LICENSE)
