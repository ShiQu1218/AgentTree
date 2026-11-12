# Shipped agents

AgentTree embeds these manifests and copies missing or older shipped versions to
`<data>/plugins` during provider setup. Equal or newer versions keep local edits.
Folders containing `.agenttree-source.json` are never overwritten.

Claude Code uses its native `claude` executable. OpenCode targets the 1.x native
`opencode` executable; its inline configuration follows the
[1.2.27 configuration loader](https://github.com/anomalyco/opencode/blob/v1.2.27/packages/opencode/src/config/config.ts).
OpenCode 2.x has a different provider schema and is not covered by this manifest.
No CLI is installed or updated by these plugins.

Both agents start only through their Start button. Resolve publishes a stable
session offer, validates the workspace and reports configuration changes as
`Restart to apply`. Stop closes the session; Restart clears its replay and starts
the current configuration. Process exit keeps the terminal replay until the next
start or stop. Several terminals can attach to the same session.

`default` means the agent's existing account and model settings. Other model
options come from available wired `llm` offers. The selected model determines
which offer supplies the environment; merely wiring an engine changes nothing.
Claude reads `ANTHROPIC_BASE_URL` from the separately tunnelled `llm.apiRoot`,
which names the server root without a version path; the CLI appends
`/v1/messages`. OpenCode's OpenAI-compatible provider reads `llm.apiBase`, which
includes `/v1`. Neither agent strips paths from an opaque tunnel URL.
For local engines the authentication value is the non-secret sentinel `local`,
as in RaspAgent. These manifests target the unauthenticated local engines from
tasks 06/08, rather than authenticated third-party model services.

## PTY templates

`command` is one executable name, `args` is an array of arguments, `dir` is a
folder, and `env` is a string map. Nothing runs through a shell. The shared
`internal/plugin/placeholders.go` from task 06 validates `{field.name}` and
`{input.port.key}` against the node's declared fields and input ports.
`ValidatePlaceholders` is shared by process and PTY nodes. Process nodes retain
strict `ExpandPlaceholders` behavior; PTY nodes use `ExpandOptionalPlaceholders`
from the same parser. Substitution happens within each argument. An argument or environment entry
with any empty placeholder is omitted. A missing directory placeholder is an
error. Structured JSON templates expand string values and keys before encoding
JSON again, preventing quotes in a model ID from injecting configuration.

`when` is a map from a placeholder expression to an override block. A block is
applied only when every placeholder is nonempty. Keys apply in lexical order;
args replace the base args and env entries merge. Blocks do not nest. The
shipped variants use `{input.llm.model}`, which is absent for the agent default.

Backend plugins can call `host.pty.open {id, command, dir?, env?, cols?, rows?}`
and `host.pty.close {id}`. `command` and `env` are arrays, matching
`session.Spec`; terminal dimensions default to 80x25. Open returns `{sessionId}`.
The ID must belong to a node resolved by that backend. Its sessions close on
node removal, backend crash or shutdown.
