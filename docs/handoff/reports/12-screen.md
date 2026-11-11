# Task 12 — Screen view

## Working behavior

- Computer publishes `{machine, supported}` on its `screen` output while Allow screen view is on (the default).
- Windows captures the primary display with pure-Go Win32 GDI calls, at a 200 ms interval, JPEG quality 60, with the long side limited to 1920 pixels. Frames remain in memory.
- One capturer serves all viewers; none starts without a viewer. The last detach cancels capture. Reconnects wait for prior capture cleanup. Identical JPEGs are suppressed, late joiners receive the cached current frame, and each viewer has one latest-frame slot.
- Authenticated local and forwarded WebSockets carry binary JPEGs. Upgrade requests reuse the existing Origin policy before forwarding strips browser credentials. Input messages close the view-only socket. Quiet streams send pings every 20 seconds.
- The screen face uses and revokes object URLs, resizes inside its node, reconnects after a dropped socket, and clears on lost/offline/unsupported offers. New visible UI text is available in English and Traditional Chinese.
- The loopback-only setting persists before taking effect, disconnects current viewers when disabled, and withdraws the offer. Invalid settings fail startup rather than silently enabling capture. Setting changes and offer publication are serialized.
- Linux and other systems publish `supported: false`; their screen node displays the translated unsupported message and their socket refuses capture.

## S5 evidence and scope

On this interactive Windows desktop, a throwaway Go probe created a D3D11 device, queried IDXGIOutput1, and successfully called DuplicateOutput. It did not implement DXGI pixel readback. GDI BitBlt/GetDIBits then produced 25 valid JPEG captures at 200 ms intervals from a 3840 x 2160 primary display: mean 64.833656 ms, worst 86.5729 ms (under the 200 ms frame budget). No pixels were saved or printed; the throwaway program was removed.

The production capture smoke check subsequently received five valid, downscaled JPEGs in 1.0666919 seconds. It reported one attached monitor. The fake-capturer test confirms that no capturer is invoked while no viewer is attached; idle CPU was not measured with an external profiler.

There is no installed WSL distribution or Linux graphical session in this environment. XGetImage and a Wayland portal could not be exercised. Linux capture is therefore explicitly disabled rather than advertised as working. Windows-only is the accepted scope option in the task brief. This is an unverified Linux spike, not a successful Linux capture result.

## Verification

Commands were run from the worktree root unless noted. All final checks below passed:

```powershell
gofmt -l .                    # no files reported
go vet ./...
go test -race ./...
$env:GOOS='linux'; $env:GOARCH='arm64'; go build ./...
$env:GOOS='windows'; $env:GOARCH='amd64'; go build ./...
```

GOOS and GOARCH were removed from the command environment afterward. Both cross-builds returned exit code 0. The complete race suite passed after updating existing fixture assertions to account for the additional built-in node.

```powershell
# In web/; node_modules was initially missing
npm ci
npm run typecheck
npm test                      # 23 tests passed
npm run build
$env:E2E_PORT='4185'; npx playwright test  # 21 tests passed
```

The new E2E test sends fake WebSocket JPEGs and checks image updates, object URL revocation, resizing and node bounds, unsupported/no-signal transitions, and the local setting toggle. Existing host-handle selectors now explicitly select `host`, since Computer has two outputs.

```powershell
$env:AGENTTREE_SCREEN_SMOKE='1'
go test ./internal/screen -run TestCaptureDesktop -v
Remove-Item Env:AGENTTREE_SCREEN_SMOKE
git diff --check
```

The smoke check is opt-in so ordinary tests do not read the desktop. Other coverage includes shared capture, latest-only delivery, identical-frame suppression, late join, last-viewer cleanup, delayed cleanup during rapid reconnect, persisted permission/reload, failed saves, ordered concurrent permission publication, missing token, foreign user, cross-site/multi-token upgrades, disabled sockets, tailnet settings refusal, and rejection of input messages. A real mesh ReverseProxy test verifies upgrade forwarding, credential stripping, the rewritten path, and a quiet stream surviving the ordinary mesh idle limit.

A second agent reviewed security and lifecycle behavior. Findings were fixed with regression coverage: multi-value Upgrade handling, capture cleanup ordering, Win32 pointer lifetime, node bounds/translation, and concurrent setting publication ordering.

## Shortcuts and unverified work

- Windows only. X11 capture, Wayland portal behavior, and runtime execution on Linux/arm64 were not tested; Linux/arm64 was cross-built only.
- Primary monitor only, as scoped by the task. A second monitor and 150% display scaling were unavailable and remain manual acceptance checks.
- GDI was selected after it met the timing budget. DXGI was only probed for duplication availability; no DXGI readback/fallback implementation ships.
- Downscaling uses nearest-neighbor sampling to avoid another dependency; fine text can lose detail.
- The per-machine setting uses its own atomic `screen-settings.json` so it does not overwrite another provider's settings. No shared settings framework was introduced.
- Resized dimensions are local UI state and are not persisted. No monitor picker, cursor overlay, keyboard control, or mouse control was added.
- Real browser-to-real-desktop viewing over two physical Tailscale devices was not verified. Backend forwarding uses actual HTTP/WebSocket servers and the mesh proxy with fake identity; browser E2E uses fake frames and the Vite server rather than the embedded production server/CSP.
- No install command, default-port daemon, service, global configuration change, push, merge, rebase, or branch switch was performed.

Allow screen view defaults to on: every device authenticated as the same Tailscale user can see the entire primary screen while viewing. Turning it off on the computer's own loopback canvas prevents new streams and closes existing viewers.
