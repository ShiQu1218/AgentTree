# AgentTree

[繁體中文](README.zh-TW.md)

A node canvas that wires your computers together. Every computer runs the same small program, they find each other through Tailscale, and each one appears on the others' canvas.

**Status: phase 1.** The canvas shows your computers and their live load (CPU, memory, GPU, VRAM). Engines, agents, terminals and plugins come in later phases; see the [design](docs/superpowers/specs/2026-11-10-agenttree-design.md).

## Requirements

- Windows x64, or Linux x64 or arm64 (including Raspberry Pi)
- [Tailscale](https://tailscale.com/download) installed and signed in, with every computer on the same Tailscale account
- Optional: computers that Tailscale does not reach can connect [through Cloudflare](docs/cloudflare.md) instead

## Install

Run one command on each computer. No administrator rights are needed.

Windows (PowerShell):

```powershell
irm https://github.com/ShiQu1218/AgentTree/releases/latest/download/install.ps1 | iex
```

Linux:

```sh
curl -fsSL https://github.com/ShiQu1218/AgentTree/releases/latest/download/install.sh | sh
```

The script downloads the program, checks it against the published checksum, installs it for your user, sets it to start when you sign in, and opens the canvas. Run the same command again to update.

On Linux the program runs as a systemd user service, so it stops when you sign out. On a computer with no screen, run `loginctl enable-linger` once to keep it running.

## Use

- `agenttree open` opens the canvas in your browser.
- Each computer appears as a node within a few seconds of being installed.
- Drag from the dot on a computer onto empty canvas and choose **Load** to watch that computer's CPU, memory and GPU.
- Drag a node to move it, double-click its name to rename it, and select it and press Delete to remove it.
- A computer that is switched off stays on the canvas, greyed out, with its last known nodes.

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
