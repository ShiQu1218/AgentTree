# Task 10 report — blocked on the model endpoint contract

## Required contract decision

Task 10 is not complete. The accepted `daemon.Core.Sessions` change from main
(`7c3b546`) was fast-forwarded with the single authorized `git merge main`.
Implementation and automated checks subsequently exposed a second contract gap:
Claude Code needs an Anthropic API root, whereas the task 06/08 `llm.apiBase`
example and current tunnel target include `/v1`.

The Anthropic SDK appends `/v1/messages` to its configured base URL:

- [SDK URL construction](https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/client.ts)
- [Messages endpoint](https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/resources/messages/messages.ts)

A temporary Windows probe exercised the real tunnel provider and consumer with
an engine target ending in `/v1`. Sending the Claude-style suffix
`/v1/messages` reached the fake engine at `/v1/v1/messages` and returned 404.
The probe passed by confirming that mismatch; it was then removed. This was a
diagnostic result, not a successful Claude request.

A consumer receives an opaque `/t/<capability>` URL, so stripping `/v1` in the
agent cannot recover the root behind a remote tunnel. Adding provider-specific
rewrites in PTY or tunnel code would work around the contract and was not done.

Proposed decision: add a separately tunnelled `llm.apiRoot` (the server root,
without `/v1`) to engine offers and use it for Claude's `ANTHROPIC_BASE_URL`.
Keep `apiBase` for OpenAI-compatible clients. This needs agreement across tasks
06/07/08/10. The checked-in Claude manifest still follows the current brief and
must be updated after that decision; it is not ready for the real example.

## Implemented and verified progress

- Built-in Workspace publishes `{machine,path}`, rejects nonexistent paths and
  files, browses folder names only, omits hidden entries, and lists Windows
  drives. The existing path dialog now navigates the drive list and back.
- The `pty` kind publishes a stable session offer without starting a session.
  Start/Stop/Restart use the same manager as Terminal WebSockets. Actions run
  asynchronously; running configuration is remembered and valid changes show
  `Restart to apply`. Invalid restart configuration preserves the running
  session. Remote workspaces and missing programs produce actionable errors.
- Chose a small `agent` face: existing Fields plus three action buttons, with
  English and Traditional Chinese labels. No generic action metadata was added.
- Model options contain `default` plus distinct model IDs from present wired
  offers. Only the selected model supplies environment values. An unavailable
  selected model produces an error instead of falling back to the agent default.
- Added shared `internal/plugin/placeholders.go` because no task 06 parser was
  present on main at merge time. `ValidateTemplate(value, graph.Type)` validates
  field/input references; `ExpandTemplate(value, resolve.Request)` expands one
  already-split argument and reports empty placeholders. PTY uses this directly;
  task 06 should use the same functions, not copy the parser. JSON templates
  expand strings and keys before re-encoding to prevent configuration injection.
- Embedded Claude Code and OpenCode manifests copy at provider startup when
  missing or older, preserve equal/newer versions, and never overwrite folders
  carrying `.agenttree-source.json`. Both use existing user settings for default.
- Backend `host.pty.open` / `host.pty.close` enforce node ownership and close PTYs
  on node removal, backend crash and shutdown. Plugin removal also closes PTYs;
  reload retains running configuration until an explicit restart.
- A real two-daemon Windows integration test verifies agent A receives A's
  loopback tunnel URL, fetches model data from B, uses its chosen workspace, and
  attaches through the authenticated Terminal WebSocket for output and input.
  This generic fake agent test uses `/models`; it does not establish Claude's
  `/v1/messages` compatibility.

## Verification

Commands ran inside this worktree. No installer, service, global configuration,
branch switch, push, rebase, additional merge, or default-port daemon was used.
Daemon integration tests allocate explicit loopback ports.

- `git merge main`: fast-forward to `7c3b546`.
- `gofmt -l .`: no output after formatting.
- `go vet ./...`: passed.
- `go test -race ./...`: passed on Windows. Includes fake agent argv/env/cwd,
  terminal echo, explicit restart, invalid restart preservation, remote workspace
  rejection, missing executable hints, placeholder/JSON injection checks,
  plugin reload/removal, backend ownership/cleanup, workspace browse, Windows
  hidden folder attributes, and two-daemon tunnel/WebSocket integration.
- `GOOS=linux GOARCH=amd64 go build ./...`: passed.
- `GOOS=linux GOARCH=arm64 go build ./...`: passed.
- `GOOS=windows GOARCH=amd64 go build ./...`: passed.
- `npm ci` in `web/`: passed, 0 reported vulnerabilities.
- `npm run typecheck`: passed.
- `npm test`: 29 tests passed.
- `npm run build`: passed; reported the existing bundle-size warning.
- `E2E_PORT=4191 npx playwright test`: 58 tests passed, including agent action
  buttons/model changes and Windows drive navigation. Vite logged ResizeObserver
  notifications during terminal resizing; the terminal assertions passed.
- `go test ./internal/tunnel -run TestTask10ClaudeEndpointProbe -v`: temporary
  diagnostic confirmed `/v1/v1/messages`, HTTP 404; probe file removed afterward.
- `git diff --check`: passed.

The first new drive-browser e2e assertion counted Strict Mode's duplicate read
as an error. It was corrected to verify the requested path and committed folder;
the complete e2e run then passed.

## Shortcuts and limitations

1. `when` supports one level of nonempty-placeholder predicates. Keys apply in
   lexical order; it has no expression language or comparison operators.
2. Agent exit status is polled every 250 ms using `session.Manager.Info` because
   the manager contract does not expose a completion notification.
3. Embedded version ordering supports numeric `major.minor.patch` only, without
   prerelease ordering. Git-managed folders always remain untouched.
4. OpenCode's manifest targets the native 1.x CLI and its
   [1.2.27 inline configuration schema](https://github.com/anomalyco/opencode/blob/v1.2.27/packages/opencode/src/config/config.ts).
   OpenCode 2.x compatibility is not implemented. No agent CLI was installed.
5. Shipped local-engine manifests use the non-secret `local` authentication
   sentinel from RaspAgent. Authenticated third-party model services are not
   configured by these manifests.

The parser was implemented here in the shape task 06 specifies because its
owner is working in parallel and its implementation was absent on main. This is
one shared parser, not a separate PTY copy.

## Not verified

- Real Claude Code or OpenCode with a real local model, or spec example 1 across
  physical machines. Claude endpoint compatibility is blocked as described above.
- Linux runtime, PTY behavior, or browser interaction: no Linux machine exists in
  this environment. Both Linux architectures cross-build successfully.
- OpenCode 2.x or authenticated external model providers.

Work is committed on `feat/10-agents`; the final handoff message lists commits.
