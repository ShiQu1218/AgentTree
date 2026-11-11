# 12 — Screen view (spike S5)

**Goal:** a Screen view node wired from a Computer shows that computer's
screen, view-only. **Security task:** it shows everything on the screen to
every device of the same Tailscale user.

**Read first:** spec section 8 ("Screen"); task 09's WebSocket section (same
auth, `Origin` check and forwarding rules — share the helper if 09 is merged).

## Spike first

Windows: capture the primary monitor at 5 frames per second as JPEG with no
visible CPU cost when nothing is watching. Try DXGI Desktop Duplication, fall
back to GDI `BitBlt`. Linux: try X11 (`XGetImage` via a pure-Go X client) and
report what Wayland allows (it normally needs a portal prompt). The Linux
result decides Linux scope; **Windows-only is an acceptable outcome** — say so
and make the Linux node show "not supported on this system".
Avoid cgo if a pure-Go path meets the bar (cross-building for arm64 depends on it).

## Build

1. Computer gets a `screen` output (type `screen`): `{machine, supported}`.
2. `internal/screen`: `Capture(ctx) (<-chan []byte)` JPEG frames, started on
   first viewer, stopped with the last. Quality ~60, downscale so the long side
   is at most 1920. Skip a frame identical to the last one.
3. WebSocket `GET /api/v1/m/{machine}/screen/ws`: binary frame = one JPEG. A
   slow viewer gets the newest frame, never a queue.
4. Built-in `screen-view` node (input `screen`, no host, `Face: "screen"`):
   draws frames to an `<img>` via object URLs (revoke the old one), resizable,
   shows "no signal" states. The canvas CSP needs `img-src blob:`.
5. A per-machine setting **Allow screen view** (`on` default / `off`),
   loopback-only like Allow access in task 11; when off the Computer publishes
   no `screen` offer and the socket refuses.

## Tests

- Fake capturer: frames reach two viewers; capture stops when the last leaves; slow viewer gets latest only.
- Auth and `Origin` tests as in task 09. Setting off → refused.
- e2e with a fake WebSocket: the image updates.
- Manual on Windows (and Linux if in scope), including a second monitor and a display-scale of 150%.

## Out of scope

Keyboard and mouse control. Choosing a monitor (primary only; note it as a shortcut).
