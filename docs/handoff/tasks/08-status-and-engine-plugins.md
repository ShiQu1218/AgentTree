# 08 — Status view, LM Studio and Strata plugins

**Goal:** the engine half of example 1: an LM Studio node on B and a Strata
node on C, each with a model select, publishing `llm` and `status`.

**Needs:** 03 (rows widget), 06, 07. **Read first:** spec section 8;
RaspAgent `internal/hub/engines/templates.go` (the working LM Studio and Strata
command lines) and `internal/hub/models`.

## Build

1. **Status view** — built-in type `status` (no host input; input `status`,
   type `status`, single wire; `Face: "status"`). Go: add to
   `graph.Builtins()` and `resolve.RegisterBuiltins` with a runtime that returns
   ok. Canvas face: shows the rows of the wired offer, read from the *source*
   node's state (`state.states[ref.machine][ref.node].outputs[ref.port]`), so
   it works for a source on any machine. Unwired: a hint to wire it.
   A node with no host input is stored on the machine whose canvas created it;
   the add menu already creates it on the source's machine.
2. **Shipped plugins** in `plugins/lmstudio/plugin.yaml` and
   `plugins/strata/plugin.yaml`, embedded with `go:embed` and copied into
   `<data>/plugins/` at start when missing or when the embedded version is newer
   (never overwrite a plugin whose folder has a `.agenttree-source.json`).
   Fields: `enabled`, `model` (options from `models`), `context`.
   Status rows: model, state, and speed / queue when the server reports them.
3. **Confirm before changing model in use** (spec "Engines"): on the canvas,
   when an engine's `llm` output has wires and the user changes `model`, ask
   first. Count wires from `state.nodes` across machines.

## Tests

- Go: built-in status type validates; embedded plugins load with task 01's loader; the copy-at-start rules.
- e2e: status view shows rows of a remote source and updates on a `state` event; the confirm dialog appears only when the engine is in use.
- Manual, on a machine with LM Studio installed (say so in the report if you
  cannot): switch on, pick a model, see `ready`, `curl` the tunnelled
  `apiBase` from a second machine and get a streamed completion.

## Out of scope

Agents (10).
