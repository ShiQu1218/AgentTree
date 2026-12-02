# Plugins: a guide for agents

You are an agent asked to install, configure or write an AgentTree plugin.
Read this whole page first. Every rule here is enforced by the loader; a
manifest that breaks one is rejected and its node types do not appear.

## 1. Where plugins live

One folder per plugin, inside this computer's AgentTree data folder:

| OS      | Plugins folder                                        |
|---------|-------------------------------------------------------|
| Windows | `%APPDATA%\AgentTree\plugins\`                        |
| macOS   | `~/Library/Application Support/agenttree/plugins/`    |
| Linux   | `~/.config/agenttree/plugins/` (or `$XDG_CONFIG_HOME`) |

```
plugins/
  my-engine/
    plugin.yaml        required, at most 256 KiB
    ui/index.html      only when a node sets ui: true
```

- The folder name must equal `name` in `plugin.yaml`.
- Work **only inside `plugins/`**. The parent data folder holds the canvas
  token, `cloudflare.json` (a secret), `access.json` and `nodes.json`. Do not
  read, copy or edit them.

## 2. Two ways to install

1. **From git (preferred for anything kept).** On the canvas: **Plugins** →
   paste an `https://` git URL and optionally a commit → confirm. AgentTree
   clones it into `plugins/<name>/` and records the source in
   `.agenttree-source.json`. Git installs are never overwritten by AgentTree.
   Requires `git` on PATH.
2. **Local folder (quick edits).** Create or edit `plugins/<name>/plugin.yaml`
   directly, then **restart AgentTree** (`agenttree restart`, or tray →
   Restart). Plugins are read only at startup and after a git install.

### Shipped plugins

`claude-code`, `opencode`, `lmstudio` and `strata` ship inside AgentTree. At
startup, a shipped copy replaces the one in `plugins/` **when the folder's
`version` is older**. To keep a local edit of a shipped plugin, raise its
`version` above the shipped one (for example `0.2.0` → `0.2.1`).

## 3. `plugin.yaml`

```yaml
name: my-engine          # [a-z][a-z0-9-]{0,31}, equals the folder name
version: 0.1.0           # compared as numbers: 0.10.0 > 0.9.0
install: Install My Engine from https://example.com   # optional: shown when a pty agent's program is missing
nodes:                   # one or more node types
  - type: my-engine.engine        # must start with "<name>."
    title: My Engine
    inputs:  [...]
    outputs: [...]
    fields:  [...]
    process: {...}       # an engine server  — or —
    pty: {...}           # an interactive agent CLI — or neither, with backend below
    ui: false            # true: draw the node with ui/index.html (sandboxed)
backend:                 # optional: your own program speaking JSON-RPC (section 7)
  command: [my-engine-backend, --stdio]
```

A node uses **at most one** of `process` and `pty`. Without either, its plugin
needs `backend`.

### Ports

```yaml
inputs:
  - {name: host, type: host}              # where the node runs; include it on almost every node
  - {name: workspace, type: workspace}
  - {name: llm, type: llm, many: true}    # many: accepts several wires
outputs:
  - {name: llm, type: llm}
  - {name: status, type: status}
```

- Port names and types: `[a-z][a-zA-Z0-9]{0,31}`. A wire joins ports of the
  same `type`.
- At most one host input, and it must be named `host` without `many`.

Port types the built-in nodes and shipped plugins use (the offer is the JSON
an output publishes; inputs read it with `{input.<port>.<key>}`):

| Type        | Offer keys                                  | Produced by            |
|-------------|---------------------------------------------|------------------------|
| `host`      | —                                           | Computer               |
| `workspace` | `path`                                      | Workspace              |
| `llm`       | `apiBase` (…/v1), `apiRoot` (no /v1), `model` | engines              |
| `session`   | `machine`, `sessionId`                      | agents (pty)           |
| `status`    | `rows: [{label, value}]`                    | engines                |
| `access`, `screen` | built-in                             | Computer               |

### Fields

```yaml
fields:
  - {name: enabled, widget: toggle, label: Enabled, default: false}
  - {name: model, widget: select, label: Model, options: {call: models}}
  - {name: context, widget: number, label: Context, default: 64000}
  - name: cli
    widget: text
    label: my-engine program
    default: my-engine
    local: true
    help: 'Keep "my-engine" if it runs in a terminal. Otherwise enter its full path.'
```

| Key       | Meaning |
|-----------|---------|
| `name`    | `[a-z][a-zA-Z0-9]{0,31}`, unique in the node |
| `widget`  | `text`, `number`, `toggle`, `select`, `path` (folder picker); display only: `rows`, `gauge` |
| `label`   | shown on the canvas |
| `default` | must fit the widget: bool for toggle, number for number, string otherwise |
| `options` | select only: a list of strings, or `{call: models}` to ask the node at runtime |
| `secret`  | never sent back to the canvas; shown as "saved" |
| `help`    | shown under **How to set this**; say what to do when the default fails |
| `local`   | the value names a program to run. Only that computer's own canvas, or a peer allowed to install plugins, may set it. **Required on any field used as a program path.** |

A process node with a toggle named `enabled` starts only while it is on.

## 4. Placeholders

Templates in commands, URLs, offers and pty settings may use:

- `{field.<name>}` — the node's value, or the field's default when unset.
- `{input.<port>.<key>}` — a key of the first wire's offer on that input,
  e.g. `{input.workspace.path}`, `{input.llm.model}`.

Rules:

- Commands are split on spaces and quotes **before** substitution and never
  run through a shell. A substituted value stays one argument, spaces
  included, so `{field.cli}` may be `C:\Program Files\X\x.exe` without quotes.
- In YAML, quote any value that starts with `{`:
  `start: "{field.cli} serve --port 1234"`.
- The program (first word) has surrounding `"` removed, so a path pasted with
  Windows "Copy as path" works.
- Every placeholder must name a declared field or input, or the manifest is rejected.

## 5. Engines: `process`

For a local server with an HTTP health check (LM Studio, Ollama-style servers).

```yaml
process:
  start:  "{field.cli} serve --host 127.0.0.1 --port 1234"   # required
  stop:   "{field.cli} stop"                                  # optional
  health: http://127.0.0.1:1234/v1/models                     # required, polled until it answers
  models: "{field.cli} list --json"                           # optional: JSON list for options {call: models}
  # or:   {command: "{field.cli} list --json", list: data.models, value: id}   # dotted list path (omit when the output is the array itself); value = key used as each option's value (default: id, then name, then path)
  startTimeout: 30m                                           # optional: how long health may fail after start (1s–1h, default 120s)
  load:   "{field.cli} load {field.model} --ctx {field.context}"    # optional, after health passes
  loaded: {command: "{field.cli} ps --json", value: identifier, match: "{field.model}"}   # optional, needs load: models already in memory
  unload: "{field.cli} unload {field.model}"                 # optional, needs load: frees a model this node loaded
  status:                                                     # optional, needs a status output
    url: http://127.0.0.1:1234/v1/stats
    rows: {Model: model.id, Speed: rates.tok_s}               # label: dotted JSON key
  offer:                                                      # what each output publishes
    llm:
      apiBase: {$tunnel: "http://127.0.0.1:1234/v1"}
      apiRoot: {$tunnel: "http://127.0.0.1:1234"}
      model: "{field.model}"
```

- URLs must be literal loopback (`127.0.0.1` / `[::1]`) with a fixed port;
  only the path and query may hold placeholders.
- Wrap URLs other computers must reach in `{$tunnel: "..."}`; AgentTree
  forwards them, so peers never see your loopback address.
- If the health URL already answers, AgentTree uses that server and does not
  start or stop it.
- An llm-api node wired to an `llm` offer whose `apiRoot` is LM Studio lists
  every downloaded LLM (not embeddings) in `/v1/models` and answers requests
  for any of them. With LM Studio's REST API (0.4+) it loads a model that is not
  loaded, with the offer's optional `contextLength`, after unloading the model
  it loaded there itself before; a model loaded by anyone else is never
  unloaded. It also unloads that model when the engine node is turned off or
  deleted (before the engine stops LM Studio's server, on the same computer
  only) and when the engine's Model changes away from it. Older LM Studio only
  lists, and its just-in-time loading loads.
  The bundled `lmstudio` plugin therefore has no `load`, so the two never stack.
- `models` must print a JSON list of strings or of objects with `id`, `name`
  or `path` (or the key named by `value`).
- With `loaded`, AgentTree skips `load` when `match` is among the listed
  values, and treats a failed `load` as success when the model shows up there
  afterwards (for example "already exists" for a model loaded by hand).
  `list` and `value` work as in `models`.
- With `unload`, AgentTree frees the model it loaded when Enabled is turned
  off or the node is deleted, and before loading another model when the expanded `unload` command
  changes (for example a new Model field). A model AgentTree did not load
  itself (one `loaded` showed was already there, or one `load` reported as
  existing) is never unloaded. A failed unload is logged and does not stop the node.
- The engine refuses to start while a `{field.*}` used by `start` or `load` is
  empty, reporting `Choose <label> before starting.`
- If health still fails after `startTimeout`, the engine is stopped. Raise it
  for large models that load slowly.
- Changing a field that appears in `start`, `stop` or `health` restarts the server.
- A missing program reports `Cannot find the program "x". Enter its full path in the "<label>" field.`
  when `start` begins with `{field.<name>}`. Always do this for programs that
  may not be on PATH.

## 6. Agents: `pty`

For an interactive CLI shown in a Terminal node (Claude Code, OpenCode).

```yaml
pty:
  command: claude                       # program; may be {field.cli}
  args: []
  dir: "{input.workspace.path}"
  env: {SOME_VAR: value}
  install: Install it from https://...  # shown when the program is missing
  mcp: true                             # give the agent this node's access tools
  when:                                 # applied only when every placeholder in the key is nonempty
    "{input.llm.model}":
      env:
        ANTHROPIC_BASE_URL: "{input.llm.apiRoot}"
        ANTHROPIC_MODEL: "{input.llm.model}"
```

- Arguments or env entries whose placeholders are empty are left out.
- `when` blocks do not nest; `args` in a block replace the base args, `env`
  entries merge.
- The node gets **Start / Stop / Restart**; wire its `session` output to a
  Terminal node to see it. See `plugins/claude-code/plugin.yaml`.

## 7. Custom programs: `backend`

`backend.command` starts one process per plugin (working folder = the plugin
folder) that speaks JSON-RPC 2.0, one JSON object per line on stdin/stdout,
lines up to 1 MiB. stderr goes to the node log.

- Core → plugin: `node.resolve {node, type, inputs}` → `{outputs, status}`;
  `node.call {node, name, args}` → any JSON; `node.remove {id}` (notification).
- Plugin → core: `host.emit {id, outputs, status}`, `host.log {id, line}`,
  `host.process.start {id, command, dir?, env?}` → `{pid}`,
  `host.process.stop {id}`, `host.pty.open {id, command, dir?, env?, cols?, rows?}`
  → `{sessionId}`, `host.pty.close {id}`. `command` is an array
  (`["prog", "arg"]`) and `env` an array of `"KEY=VALUE"`; nothing runs
  through a shell. Processes and terminals a node starts stop when the node is
  removed or AgentTree exits.
- A crashed backend restarts with backoff (1 s … 60 s).

Custom node faces (`ui: true`): see `examples/plugins/hello-ui/`.

## 8. Checklist after a change

1. `plugin.yaml` parses as YAML and follows sections 3–6.
2. Every program path is a `{field.*}` with `local: true`, a sensible
   `default` and a `help` that says how to find the full path.
3. `version` raised when editing a shipped plugin.
4. Restart AgentTree, then open **Plugins** on the canvas: the plugin is
   listed with its version and **no error**. A load error is shown there and in
   `agenttree.log` in the data folder.
5. Right-click the canvas → the new node type is listed under this computer.
   Add it, turn it on, and read its status line and node log.

Never install a plugin from a source the person did not name: a plugin runs
programs with the signed-in user's rights.
