# Task 08: stopped pending a process manifest contract change

## Required change before implementation

The declarative `process.models` contract needs a way to select a list inside
a JSON object. Task 06 explicitly accepts only a top-level JSON list of strings
or objects with `id`, `name`, or `path`. Strata's documented CLI emits an object
containing `models` (installed models) or `presets` (saved launch presets), not
a top-level list. Its preset records have a `name`, which is suitable for the
proven `strata launch --preset ...` command once the list can be selected.

An example of the small extension to agree on is an optional list selector
alongside the existing command, preserving existing string-form manifests.
The exact syntax and validation belong in the task 06 contract; none were
implemented here. The existing placeholder parser and process engines were
read, not replaced. A shell pipeline, helper executable, or hard-coded model
list would bypass the requested YAML-only integration, so none was added.

Evidence:

- `docs/handoff/tasks/06-process-engines.md`, "The block", specifies the
  top-level-list response and forbids running commands through a shell.
- `internal/plugin/process.go:500` unmarshals directly into `[]any` and returns
  `Models command must return a JSON list` for an object.
- Upstream [Strata CLI](https://github.com/Niko1221/Strata/blob/main/strata_cli/launch/cmd.py)
  handles `strata launch --list-presets --output json` by emitting
  `{schema_version: 1, ok: true, presets: [...]}`.
- Upstream [installed-model discovery](https://github.com/Niko1221/Strata/blob/main/strata_control/models.py)
  returns an object containing `models` from `list_installed()`, consumed by
  `strata models list --output json` in
  [the CLI](https://github.com/Niko1221/Strata/blob/main/strata_cli/cli.py).
  These upstream sources were inspected on 2026-11-11; Strata is not installed
  on this machine, so its installed-release behavior was not verified.

There is also a status integration detail to resolve before shipping:
`process.status.rows` currently supports scalar dotted object keys only and
replaces an `offer.status` value outright. It cannot combine static model/ready
rows from an offer with polled rows, or traverse model arrays. This must be
accounted for when agreeing on a real-engine status mapping; no schema or
runtime workaround was introduced here.

Per the run's stop-on-contract-change rule, implementation stopped at this
point. Task 08 is **not complete**. The status built-in/face, shipped manifests,
embedding/copy rules, model-change confirmation, and their new tests have not
been implemented. Only this report is committed.

## What works and verification

The existing baseline remains unchanged. Checks were run on Windows in this
worktree; passing baseline tests do not establish task 08 functionality.

- `gofmt -l .`: no output.
- `go vet ./...`: passed.
- `go test -race ./...`: passed, all packages.
- `GOOS=linux GOARCH=amd64 go build ./...`: passed.
- `GOOS=linux GOARCH=arm64 go build ./...`: passed.
- `GOOS=windows GOARCH=amd64 go build ./...`: passed.
- In `web/`, `npm ci`: passed, 70 packages installed, zero audit findings.
  `node_modules` was initially missing.
- In `web/`, `npm run typecheck`: passed.
- In `web/`, `npm test`: passed, 29 tests.
- In `web/`, `npm run build`: passed; existing bundle-size warning remains.
- In `web/`, `E2E_PORT=4192 npx playwright test`: passed, 56 tests.
  Existing ResizeObserver and color-environment warnings remain.
- `git diff --check`: passed.

The `GOOS`/`GOARCH` and `E2E_PORT` values above were set with PowerShell's
`$env:` syntax in the respective command process.

## Shortcuts, unverified behavior, and side effects

- No implementation shortcuts were taken; the required work is blocked rather
  than delivered with substitute behavior. No dependency or parser was added.
- Linux runtime remains unverified because no Linux machine is available. Both
  Linux cross-builds pass; absence of Linux hardware is not the blocking reason.
- No real engine was enabled, no model was loaded or switched, and no remote
  streamed completion or tunnel request was tested. The requested second-machine
  manual scenario was not attempted after the contract blocker was established.
- LM Studio CLI `lms.exe` version 1.3.3.0 is installed. `lms ls --help` and
  `lms ls --llm --json` were run to inspect the real response. The latter
  printed `Waking up LM Studio service...` before returning model records with
  `modelKey` and `path`. This unexpectedly awakened LM Studio outside the
  worktree and was a deviation from the no-services constraint. No explicit
  service-start command was issued. The service was not stopped afterward,
  because its prior state and other users could not safely be inferred.
- No `agenttree install`, default-port 7717 daemon, push, merge, rebase, branch
  switch, or explicit global configuration/service command was run. Filesystem
  writes performed by this task were confined to this worktree; the LM Studio
  CLI's own service-related writes were not inspected.

## Commits

- `docs: report task 08 process manifest blocker` (this report).
