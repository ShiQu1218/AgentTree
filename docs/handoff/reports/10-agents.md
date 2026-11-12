# Task 10 report — implemented, automated verification complete

## Result

Workspace nodes, declarative PTY agents, model selection, agent action buttons,
embedded Claude Code/OpenCode manifests, and backend PTY methods are implemented.
The API-root blocker in the previous report is resolved by the approved
`llm.apiRoot` contract from main (`b42a790`). Physical-machine example 1 and Linux
runtime remain unverified; the automated Windows integration uses fake CLIs and
an HTTP model server.

This run merged main once as authorized. Its task 06 placeholder implementation
and tests replaced task 10's original parser. There is exactly one placeholder
regex and one expansion implementation in `internal/plugin/placeholders.go`.
The main `SplitCommand`, nested input-key lookup, first-wire rule, strict
`ExpandPlaceholders` and `ExpandCommand` APIs remain. PTY now calls the shared
`ValidatePlaceholders` and `ExpandOptionalPlaceholders` APIs; there are no
`ValidateTemplate` or `ExpandTemplate` copies or compatibility wrappers.

## What works

- Built-in Workspace publishes `{machine,path}`, rejects nonexistent paths and
  files, browses folder names only, omits hidden entries, and lists Windows
  drives. The existing folder dialog navigates drives and their parent list.
- PTY Resolve never starts/restarts a session. It publishes a stable session
  offer and validates local workspace ownership. Start/Stop/Restart use the same
  manager as Terminal WebSockets. Running configuration is remembered; valid
  changes show `Restart to apply`. Invalid restarts preserve the existing process.
  Missing executables name the command and manifest install hint.
- Chose a small `agent` face: existing Fields plus Start/Stop/Restart buttons,
  translated in English and Traditional Chinese. No generic action metadata.
- Model options include `default` and distinct model IDs from present wired
  offers. PTY selects the matching model's offer before shared expansion; an
  unavailable selected model cannot silently fall back to the agent default.
- Shared optional expansion drops arguments/env entries with missing or empty
  placeholders. Scalars, defaults, nested input keys, spaces and quotes work;
  NUL and non-scalar values remain errors. Inserted text is never reparsed.
  JSON templates expand strings/keys and then encode JSON, preventing injected
  quotes from changing OpenCode configuration. Process expansion stays strict.
- Claude Code uses `{input.llm.apiRoot}` for `ANTHROPIC_BASE_URL`; OpenCode keeps
  `{input.llm.apiBase}`. Both inherit existing account/model settings for their
  default option. Claude's manifest version is now 1.0.1 so an existing shipped
  1.0.0 manifest is upgraded. Git-managed folders are preserved.
- A real two-daemon Windows integration loads the shipped Claude manifest,
  replaces its executable with the fake CLI, and sends both requests from A:
  `GET apiBase/models` reaches B at `/v1/models`, and
  `POST apiRoot/v1/messages` reaches B at `/v1/messages`, not `/v1/v1/messages`.
  Both delivered URLs point to A's loopback tunnel. Output and input pass through
  the authenticated Terminal WebSocket; cwd is the chosen local workspace.
- Fake engine offers, the process fixture and the loader's LM Studio test fixture
  include independently tunnelled `apiRoot` and `apiBase` values. Task 08's
  production LM Studio and Strata manifests were not edited.
- Backend `host.pty.open` / `host.pty.close` enforce node ownership. Node removal,
  backend crash/shutdown and plugin removal close PTYs. Reload keeps a running
  PTY until explicit restart; replacing its type with a different runtime kind
  now retires the old session after the host accepts the replacement. Provider
  setup and shutdown retain both task 06 process and task 10 PTY support.
- Fixed an existing Windows 11 24H2 exit race found by the full suite. Natural
  exit now uses `ReleasePseudoConsole`, drains output to EOF, and only then frees
  the ConPTY handle. The existing close-once guard serializes this with explicit
  Stop. Older Windows keeps the original synchronous-close fallback. No delay or
  retry was added. See the
  [Microsoft lifecycle reference](https://learn.microsoft.com/en-us/windows/console/releasepseudoconsole).

## Verification

All commands ran in this worktree. No installer, service, global configuration,
branch switch, push, rebase, unapproved merge, or default-port daemon was used.
Daemon tests allocate explicit loopback ports. `web/node_modules` already existed
from the preceding successful `npm ci`; it did not need reinstalling this run.

- `gofmt -l .`: no output.
- `go vet ./...`: passed.
- `go test -race ./...`: passed on Windows, including merged task 06 tests.
- `go test ./internal/plugin ./internal/daemon ./plugins -run 'TestPlaceholders|TestPTY|TestFake|TestJSON|TestOptional|TestShipped|TestAgentAcross' -v`:
  passed. Covers shared parser compatibility, JSON escaping, dropping rules,
  shipped environments, argv/env/cwd, restart/removal, and dual-daemon requests.
- `go test -race ./internal/plugin -run 'TestHostReloadRetires|TestPTYReload' -v`:
  passed; covers process preservation and cleanup after changing runtime kind.
- `GOOS=linux GOARCH=amd64 go build ./...`: passed.
- `GOOS=linux GOARCH=arm64 go build ./...`: passed.
- `GOOS=windows GOARCH=amd64 go build ./...`: passed.
- In `web/`, `npm run typecheck`: passed; `npm test`: 29 tests passed;
  `npm run build`: passed.
- `E2E_PORT=4191 npx playwright test`: 58 tests passed, including agent action
  buttons/model changes, Windows drive navigation and terminal interaction.
- `git diff --check`: passed.

The first full Go run exposed `TestSessionExitAndReplay` dropping the final
output on Windows. A targeted 20-run repetition reproduced it twice. After the
ConPTY lifecycle fix, both commands passed:

- `go test -race ./internal/server -run TestSessionExitAndReplay -count=30`
- `go test -race ./internal/session -run TestFinalOutputBeforeExit -count=30`

The new regression helper writes once and exits immediately, with no sleep; the
test requires output before the exit event and in subsequent replay.

The build reports the existing bundle-size warning. Vite logs ResizeObserver
notifications during terminal resizing; terminal assertions still pass.

## Shortcuts and limitations

1. `when` supports one level of nonempty-placeholder predicates. Keys apply in
   lexical order; there is no expression language or comparison operator.
2. Agent exit status is polled every 250 ms using `session.Manager.Info`; no new
   manager completion-notification contract was introduced.
3. Embedded version ordering supports numeric `major.minor.patch` only, without
   prerelease ordering. Git-managed folders always remain untouched.
4. OpenCode targets the native 1.x CLI and the
   [1.2.27 inline configuration schema](https://github.com/anomalyco/opencode/blob/v1.2.27/packages/opencode/src/config/config.ts).
   OpenCode 2.x compatibility is not implemented. No agent CLI was installed.
5. Shipped local-engine manifests use the non-secret `local` authentication
   sentinel from RaspAgent. They do not configure authenticated third-party
   model services.
6. The shared task 06 parser uses the first wire for an input. PTY filters its
   `llm` input by the selected model first; duplicate model IDs use the first
   matching offer. Indexed many-input syntax was not added.

## Not verified

- Real Claude Code or OpenCode with a real model, or spec example 1 across
  physical machines. Automated tests replace the CLI executable and model server.
- Linux runtime, PTY behavior or browser interaction: no Linux machine exists
  here. Both Linux architectures cross-build successfully.
- OpenCode 2.x and authenticated external providers.
- The older-Windows fallback when `ReleasePseudoConsole` is unavailable; only
  this Windows machine was exercised.

## Commits

- `fb9aa11 feat: add PTY agent and workspace foundation`
- `cda2f5c merge: integrate shared process parser and API root contract`
- `331cdcc fix: drain Windows terminal output before releasing ConPTY`
- Final implementation/report commit: hash listed in the handoff message.
