# Phase 1 verification

Date: 2026-11-10. Machine: Windows 11 x64, Tailscale 1.104.5.

## Done on this machine

| Check | Result |
|---|---|
| `agenttree install` copies the binary, registers start at sign-in, starts the daemon | Pass |
| The canvas shows this computer; a Load node added by dragging shows CPU, memory, GPU and VRAM that change every second | Pass |
| Nodes are still there after the daemon restarts | Pass |
| Loopback without the token is refused (401); a wrong `Host` is refused (403) | Pass |
| The Tailscale address answers this machine's own identity (200) | Pass |
| No LAN address answers on port 7717 | Pass (4 addresses tried, none answered) |
| `agenttree install` over a running copy leaves exactly one process | Pass |
| `agenttree uninstall` removes the binary, the sign-in entry and the process, and keeps the data folder | Pass |
| A tailnet device that does not run AgentTree is ignored with one log line | Pass (the Raspberry Pi) |

## Not done yet

| Check | Why |
|---|---|
| The daemon starts after signing out and in, with no console window | Needs a person at the machine |
| Two computers see each other; a node created on one appears on the other | Needs AgentTree on a second machine. Covered only by in-process tests so far |
| Switching one computer off greys out its nodes on the other within 45 seconds | Same |
| Linux and Raspberry Pi: install, systemd user unit, Tailscale CLI output | No Linux run yet. The code cross-compiles; nothing was executed |
| `install.ps1`, `install.sh` and the release workflow | Need a published release |
