# 13 — Loose ends

Small, independent fixes. Each is its own commit with its own test. Background
for the phase-1 items is in `docs/verification/phase-1-ledger.md`.

## From the node core

1. **Moving a node keeps the wires that start at it.** A move is create + delete
   (`onConnect` in `web/src/Canvas.tsx`), so the node gets a new ID and wires
   from its outputs to other nodes are lost. After the create succeeds and
   before the delete, patch every node (on any online machine) whose inputs
   reference the old `{machine, node}` to reference the new one; skip and warn
   for nodes on offline machines. e2e test with one dependent.
2. **Wiring across machines checks the type on the canvas only.** That is by
   design, but the error shows up as a node status. Add an e2e test that a
   mismatched remote offer shows the engine's "takes X wires" message on the node.
3. **Snapshot size.** `internal/mesh` reads a peer's events with no cap on one
   event's size. Cap an event at 4 MiB in `event.Read` and treat a larger one as
   a broken stream.
4. **Secret fields leave the machine in snapshots.** Until now no type has one.
   In `internal/server/local.go`, replace the value of every field whose
   `Field.Secret` is true with `""` plus a parallel `"secretSet": ["name", ...]`
   list on the node in events and GET responses; the runtime still receives the
   real value. Update the canvas (task 03 item 5 masks; this stops sending).

## From phase 1

5. **First start with Tailscale down opens no listener** (`daemon.bootstrap`
   waits). Serve a tiny loopback page saying "Waiting for Tailscale" with the
   reason, then switch to the real handler once the identity is known.
6. **A banner when Tailscale is down** while running: `machines` event gains
   nothing; add a `tailnet` event `{available: bool, reason}` from the daemon
   and a bar on the canvas.
7. **"Reconnecting…" forever after the token expires.** When the event stream
   fails, the canvas probes `GET /api/v1/machines`; on 401 it shows "Run
   `agenttree open` again" instead.
8. **`agenttree open` sends the token to whatever holds port 7717.** The daemon
   writes a PID file (0600) at start and removes it at exit. `open` reads it,
   confirms that process is alive and is `agenttree`, and otherwise refuses
   with "AgentTree is not running; another program is using port 7717".
9. **Corrupt `nodes.json` is only logged.** Expose `store` load warnings through
   `/api/v1/local/info` (`warnings: [...]`) and show them once on the canvas.
10. **Linux unit file**: escape `%` in the executable path and add
    `Wants=network-online.target`. Test `unitFile` with such a path.
11. **`xdg-open` on a headless machine fails silently**: print the URL to open instead.
12. **Windows reinstall stops the daemon before the copy succeeds**: copy to
    `agenttree.exe.new` first, then stop, replace and start.
13. **Same-named computers**: Load and other hosted nodes do not say whose they
    are. Show the DNS name under the title when `showDns` would be true for the
    node's computer.
14. **`agenttree update`**: port RaspAgent `cmd/agent/update.go` (download the
    release for this OS/arch, verify the checksum, run `install`).

Not verified in phase 1 and still open — do these by hand when hardware is
available and record the result in `docs/verification/`: two real machines
seeing each other; Linux and Raspberry Pi runtime; start at sign-in without a
console flash on Windows; the one-line install scripts against a real release.
