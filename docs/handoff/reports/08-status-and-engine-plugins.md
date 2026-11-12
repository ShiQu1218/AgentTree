# Task 08: status views and shipped engine plugins

Implemented on Windows in `feat/08-status-and-engine-plugins`. This supersedes
the earlier blocked report. Main was merged once, as authorized, to include
the approved `process.models` contract from `649d91d`.

## What works

- `process.models` accepts the original command string unchanged, or
  `{command: "...", list: "result.presets"}`. Dotted keys traverse objects and
  must select an array. Items keep the existing string/id/name/path handling.
  Missing keys, non-arrays, malformed configuration, and unknown placeholders
  fail with errors. The existing parser, argument expansion, limits, logging,
  and cancellation are reused; commands never run through a shell.
- Built-in `status` has one single-wire status input, no host input, no outputs,
  and an ok runtime. Its face reuses the rows widget and reads the source
  machine/node/port state directly. Remote state events update it. Unwired
  views show a hint; missing/offline offers show unavailable instead of old
  readings. The add menu creates it on the source machine without a host wire.
- Model changes ask for confirmation when the engine's declared LLM outputs
  have wires. Counts include local, remote, and known offline dependents.
  Cancel restores the selection without a PATCH. Unused engines, other fields,
  and resetting to the same effective default do not prompt. New messages have
  English and Traditional Chinese translations.
- Both plugin manifests are embedded and copied before `Host.LoadAll` at
  startup. Missing copies are installed; older bundled copies are upgraded.
  Equal/newer copies remain unchanged. Any `.agenttree-source.json` entry,
  including empty/invalid contents, prevents replacement. Unknown versions are
  preserved and reported. Writes use `os.Root`, a synced temporary file, and
  rename; installation errors are logged without blocking other plugins.
- LM Studio and Strata default to disabled and expose enabled/model/context
  fields and llm/status outputs. API offers keep the existing `$tunnel` marker.
  No dependency was added; task 10/agents was not implemented.
- LM Studio lists local LLMs, loads the selected path, and assigns that path as
  the API identifier. Startup explicitly binds `127.0.0.1:1234`. Its offer has
  model/ready rows after successful loading.
- Strata lists saved launch presets with the new object form. Launch applies
  preset/context, local access, port 8080, no TUI, and no API key. Stop is scoped
  to the selected preset. Existing `process.status.rows` maps `/v1/telemetry`
  model.id, instance.state, rates.answer_tok_s, and work.queued to rows. Missing
  or non-scalar values are omitted. The status schema was not extended.

## Verification

All final automated checks passed on Windows:

- `gofmt -l .`: no output; `git diff --check`: passed.
- `go vet ./...` and `go test -race ./...`: passed, all packages.
- `GOOS=linux GOARCH=amd64 go build ./...`: passed.
- `GOOS=linux GOARCH=arm64 go build ./...`: passed.
- `GOOS=windows GOARCH=amd64 go build ./...`: passed.
- In web/: `npm run typecheck`, `npm test` (30 passed), and `npm run build` passed.
- In web/: `E2E_PORT=4192 npx playwright test`: 61 passed.

Variables above used PowerShell's `$env:` syntax in their command process.
`npm ci` was run when node_modules was initially missing (70 packages, zero
audit findings); it was not needed again after resuming. Existing bundle-size,
ResizeObserver, and color-environment warnings remain; they did not fail checks.

New Go tests cover both models forms, nested/empty/missing/non-array/null
responses, rejected array traversal, invalid items/configuration, status type
and runtime, embedded manifests loading, disabled startup registration, and
missing/older/equal/newer/git-source/unknown-version copy rules. Existing tests
exercise fake Windows engine processes, not real LM Studio or Strata.
Five new e2e tests cover remote status updates and unavailable/unwired states,
source-machine creation, confirmation counts/cancel/accept, unused engines,
other fields, and resets to the same effective model default.

Read-only `lms server start --help` and `lms load --help` confirmed bind, port,
context, and identifier flags; these were help queries, not start/load actions.
Strata mappings were inspected in upstream [launch CLI](https://github.com/Niko1221/Strata/blob/main/strata_cli/launch/cmd.py),
[telemetry client](https://github.com/Niko1221/Strata/blob/main/strata_cli/client.py),
and [server](https://github.com/Niko1221/Strata/blob/main/serve/server.py).
Strata is not installed here; source inspection is not runtime verification.

## Every shortcut and follow-up

- LM Studio publishes template model/ready rows; starting/loading/error remain
  the node runtime status. Live per-model state/speed/queue requires selecting
  model-array entries and possibly completion statistics. That needs separate
  status-contract approval; no schema extension was made here.
- Strata's selection and llm.model value are the saved preset name. The status
  row shows its actual API model ID. Current upstream inference code accepts
  other requested model names; installed-release compatibility is unverified.
  Response-derived offer values need separate support; no helper script was added.
- Bundled version comparison supports numeric major.minor.patch only. Custom
  or prerelease versions are preserved with a warning. Extend comparison when
  a bundled prerelease ships. Equal-version local edits are preserved; older
  non-git copies are replaced as requested.
- Confirmation uses the browser's native dialog and the nodes known to the
  canvas. It is not a server-side model lease or a lock against other clients.
- Existing process behavior remains: fixed ports allow one instance of each
  engine per machine; healthy existing servers are adopted, not owned/stopped.
  Adopting an existing Strata server does not apply a different preset/context
  because this manifest has no separate load command. Check its actual model
  in the rows. LM Studio loads the new model without unloading other models,
  so switching can retain memory. Task 06 lifecycle behavior was not changed.
- Strata needs saved presets and a CLI/server supporting JSON preset listing
  and `/v1/telemetry`; older versions have no fallback. Presets may require
  missing engine/model downloads. API keys are disabled only for the loopback
  launch. An adopted protected server cannot use the existing unauthenticated
  process polling.

## Unverified behavior and operational boundaries

- Linux runtime remains unverified because no Linux machine is available.
  Both Linux cross-builds pass; this was not treated as a failed spike.
- The manual on/pick-model/ready/second-machine tunnelled streamed completion
  scenario was not run: the owner prohibits starting/stopping/loading models
  in the user's LM Studio. Its server/models were left untouched during the
  resumed implementation. Real Strata startup, switching, telemetry, GPU
  behavior, and streaming remain unverified. Cross-machine browser tests use
  controlled events; process tests use the fake engine.
- During the earlier blocked run, `lms ls --llm --json` unexpectedly printed
  `Waking up LM Studio service...`. This previously reported side effect is
  retained here; no attempt was made to stop that service.
- During the resumed implementation there was no agenttree install, daemon on
  port 7717, push, rebase, branch switch, additional merge, global config edit,
  or service-control action. Source changes stayed in this worktree.

## Commits

- `807cb20 docs: report task 08 process manifest blocker` (earlier, superseded).
- `bb6c63e chore: merge approved process models contract from main` (the single
  authorized merge, including upstream `649d91d`).
- `19e0afa feat(plugin): select nested model lists from command output`.
- `aff2569 feat: ship engine plugins and remote status views`.
- `docs: report task 08 implementation and verification` (this report).
