# 01 — Plugin manifests

**Goal:** a folder `<data>/plugins/<name>/plugin.yaml` becomes node types on the
canvas. After this task a plugin's nodes can be placed, wired and edited; they
show status `error: "this plugin needs a backend"` until tasks 02/06/10 give
them something to run.

**Read first:** handoff `README.md` sections 1–3; spec section 7 ("Manifest",
"Three levels of plugin").

## Build

New package `internal/plugin`.

1. `manifest.go` — parse and validate `plugin.yaml` (dependency approved: `gopkg.in/yaml.v3`).

   ```go
   type Manifest struct {
       Name, Version string
       Backend *BackendSpec          // optional: {Command []string}
       Nodes   []NodeSpec
   }
   type NodeSpec struct {
       Type    graph.Type            // from type, title, inputs, outputs, fields
       Process map[string]any        // raw `process:` block, validated by task 06
       PTY     map[string]any        // raw `pty:` block, validated by task 10
   }
   func Load(dir string) (Manifest, error)
   ```

   Rules: `name` matches `^[a-z][a-z0-9-]{0,31}$` and equals the folder name;
   every node type name is `<plugin name>.<something>`; each `graph.Type` passes
   `graph.ValidateType`; `Type.Plugin` is set to the plugin name; `Face` is not
   allowed in a manifest; unknown YAML keys are an error naming the key; a node
   has at most one of `process`, `pty`; file size capped at 256 KiB.
   Error messages name the file and the field, for a person editing YAML.

2. `host.go` — the plugin host.

   ```go
   // Kind builds runtimes for one kind of node: "process", "pty" or "backend".
   type Kind interface {
       Runtime(m Manifest, n NodeSpec, dir string) (resolve.Runtime, error)
   }
   type Host struct{ /* ... */ }
   func NewHost(c daemon.Core, kinds map[string]Kind) *Host   // take only what you need from Core
   func (h *Host) LoadAll() []error      // every folder under <DataDir>/plugins; one bad plugin does not stop the rest
   func (h *Host) Reload(name string) error   // re-read one plugin: unregister its old types, register the new
   func (h *Host) Remove(name string)
   func (h *Host) Plugins() []Info       // name, version, node type names, load error if any
   ```

   A node whose kind has no `Kind` registered gets a runtime that returns
   `errors.New("This node needs a newer AgentTree: <kind> plugins are not supported yet.")`.
   (`internal/plugin` must not import `internal/daemon` if that makes a cycle —
   pass `Registry` and `DataDir` instead.)

3. Call it from `cmd/agenttree/setup.go` with an empty `kinds` map. Log each load error.

4. `GET /api/v1/local/plugins` and `/api/v1/m/{machine}/plugins` returning `Plugins()`.
   `onMachine` in `internal/server/canvas.go` currently rebuilds only node
   paths; extend it so this route forwards too, with a test.

## Tests

- Table test of valid and invalid manifests (each rule above), using `testdata/` folders. Include the spec's LM Studio example.
- `LoadAll` with one good and one broken plugin: good one registered, error returned for the other.
- `Reload` after the file changed: removed types unregistered, a canvas stream gets a `types` event (see `internal/server/state_test.go` for the pattern).
- A plugin trying to register `load` or another plugin's type name is refused.
- End to end in `internal/daemon`: write a plugin folder into the data dir, start the daemon, create a node of that type over HTTP, expect status `error` with the "needs a newer AgentTree" text.

## Out of scope

Running anything (02, 06, 10). Placeholders (06). Installing from git (05). UI folders (04).
