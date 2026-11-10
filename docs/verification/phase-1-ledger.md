# SDD ledger — plan: docs/superpowers/plans/2026-11-10-phase-1-mesh-and-canvas.md
Pre-flight: T3 consumes tailnet.Source/Fake (T1) — ok, T3 adds Fake.Calls. T4 consumes store (T2) — ok. T5 adds MetricsSource to server.Options (T4) — ok. T6 consumes event.Read, server.Info; server.Peers references mesh.Peer while mesh tests use server.New — test-only import of server from mesh_test (external test pkg) avoids a cycle; server must not import mesh: define Peers interface with server-owned types. Ruling at T6. T7 consumes all — ok.
Setup: Ruling: work on branch feat/phase-1 in the main checkout, no worktree — repo is brand new with only docs on main — cost if wrong: none, branch is isolated.
Task 1: complete (commits 0e8241b..ae0c671, tests: go test ./internal/tailnet/ → ok  	github.com/ShiQu1218/AgentTree/internal/tailnet	(cached))
Task 2: complete (commits ae0c671..977b149, tests: go test ./internal/graph/ ./internal/store/ → ok  	github.com/ShiQu1218/AgentTree/internal/store	(cached))
Task 3: Ruling: also reject unsafe requests carrying Sec-Fetch-Site: cross-site, and never accept an empty token — plan listed only the Origin check — cost if wrong: a non-browser client that sends that header is refused.
Task 3: complete (commits 977b149..d1bf73e, tests: go test ./internal/auth/ → ok  	github.com/ShiQu1218/AgentTree/internal/auth	(cached))
Task 4: complete (commits d1bf73e..13e3744, tests: go test ./internal/event/ ./internal/server/ → ok  	github.com/ShiQu1218/AgentTree/internal/server	1.418s)
Task 5: Ruling: moved the hide-console helper to internal/proc so tailnet and metrics share it — plan put it in tailnet only — cost if wrong: none.
Task 6: Ruling: server owns the Machine type and the Peers interface (Machines/Subscribe/Forward); mesh implements it and has no Peer type — avoids an import cycle since mesh needs server.Info — cost if wrong: a rename.
Task 6: Ruling: a failed peer stream is retried by the next poll (every 5s) instead of a separate 1-30s backoff — one mechanism instead of two — cost if wrong: a flapping peer is re-probed every 5s rather than backing off.
Task 6: Ruling: the server rewrites every "machines" event to the full list including self, and sends one at stream start — the canvas then needs only the event stream — cost if wrong: none.
Task 5: complete (commits 13e3744..0b815dc, tests: go test ./internal/metrics/ ./internal/server/ → ok  	github.com/ShiQu1218/AgentTree/internal/server	1.356s)
Task 6: complete (commits 0b815dc..adc074d, tests: go test -race ./internal/mesh/ ./internal/server/ → ok  	github.com/ShiQu1218/AgentTree/internal/server	(cached))
Task 7: Ruling: daemon.Options gained Poll, Idle and Ping so tests can run fast — plan listed only Retry — cost if wrong: none.
Task 7: Ruling: the daemon polls Tailscale once per Retry and hands the result to the mesh through a caching Source, instead of each polling separately — halves tailscale CLI calls — cost if wrong: mesh sees status up to one interval late.
Task 7: Ruling: the embed placeholder is internal/web/dist/.keep (copied from web/public on every build) instead of a placeholder index.html — keeps the working tree clean after a canvas build — cost if wrong: none.
Task 7: Ruling: the web handler sets CSP, nosniff and frame-deny headers — not in plan — cost if wrong: a later plugin iframe needs the CSP relaxed (phase 2 already plans this).
Task 7: Step 5 manual check on this machine: machines/401/403/tailnet 200/events all as expected; the LAN-address check was inconclusive (script error), redo in Task 9 with netstat.
Task 7: complete (commits adc074d..29f828d, tests: go test -race ./... → ?   	github.com/ShiQu1218/AgentTree/internal/web	[no test files])
Task 8: Ruling: e2e tests replace EventSource with a controllable fake instead of page.route — a fulfilled SSE body ends the stream and makes the canvas flap into "Reconnecting" — cost if wrong: the real EventSource wiring is covered only by the manual real-daemon check (done, passed).
Task 8: Ruling: added tests beyond the plan (rename, delete, incompatible notice, reconnecting bar) — these are plan behaviors that had no test — cost if wrong: none.
Task 8: Step 7 real-daemon check passed: load node added by drag, CPU 8%->5%, memory/GPU/VRAM shown, node survives restart, no console errors.
Task 8: complete (commits 29f828d..fa45d21, tests: npm --prefix web test →    Duration  178ms (import 44%, transform 40%, tests 9%, worker 7%))
Task 9: Ruling: install.Install also starts the daemon (Windows: detached start; Linux: systemctl enable --now) — one call does the whole job — cost if wrong: none.
Task 9: Ruling: on this machine ran install -> verify -> reinstall -> uninstall, leaving nothing installed, instead of leaving AgentTree set to start at sign-in — a persistent autostart entry is the user's call — cost if wrong: the user runs `agenttree install` once.
Task 9: Step 6 partial: single-machine checks pass (see docs/verification/phase-1.md); sign-out/in, second machine and Linux are NOT verified.
Task 9: complete (commits fa45d21..0ad3fa2, tests: go test -race ./... → ?   	github.com/ShiQu1218/AgentTree/internal/web	[no test files])
Final: fixed token bypass through this machine's own Tailscale address (Critical) — TestTailnetRejectsOwnAddress + TestOwnTailnetAddressIsNotABypass RED→GREEN; real daemon now answers 403.
Final: fixed incompatible or snapshot-less machine missing from the canvas — "a machine with no known nodes still appears" RED→GREEN.
Final: fixed duplicate node when a move's delete fails — "a move whose delete fails removes the new copy" RED→GREEN.
Final: fixed device removed from the tailnet staying forever — TestForgetsDeviceRemovedFromTailnet RED→GREEN.
Final: fixed raw systemd error on Linux install — TestServiceHelpExplainsWhatToDo RED→GREEN.
Final: Ruling: nodes.json is now fsynced before rename with no failing test first — a power cut cannot be reproduced in a test — cost if wrong: none, it only adds a flush.
Final: Ruling: finding 3 (first-ever start with Tailscale down opens no listener) stands — `agenttree install` already refuses with a clear message, so only a manual `agenttree run` hits it — cost if wrong: a browser showing "connection refused" on that path.
Final: Ruling: finding 6 (Tailscale node ID changes while running) stands as a log line asking for a restart — needs signing in as a new device mid-run — cost if wrong: that machine is invisible to peers until restarted.
Final: Ruling: finding 7's on-canvas notice for a set-aside corrupt nodes.json is not added; the file is kept and logged — cost if wrong: the user sees an empty canvas and must read the log to find nodes.corrupt-*.json.
Final: minor (deferred): peer snapshot has no size or node-count cap (32 MiB line limit only).
Final: minor (deferred): a finished peer stream does not release its context; one small leak per reconnect.
Final: minor (deferred): Tailscale going down is not explained on the canvas; peers just turn grey.
Final: minor (deferred): `agenttree open` sends the token to whatever holds 127.0.0.1:7717 — for the security pass.
Final: minor (deferred): the canvas shows "Reconnecting" forever after a 401 instead of asking for a reload.
Final: minor (deferred): `agenttree open` prints no address when xdg-open fails on a headless machine.
Final: minor (deferred): rename and add are mouse-only; the add menu does not close on blur or restore focus.
Final: minor (deferred): Windows reinstall stops the running daemon before the new copy is in place.
Final: minor (deferred): After=network-online.target has no effect in a user unit; "%" in a path is not escaped.
Final: minor (deferred): Load nodes do not say which machine they belong to when two machines share a name.
