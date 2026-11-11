# 03 — Canvas widgets

**Goal:** the field form covers everything a declarative plugin needs.
Web-only task, plus one small Go route already described in task 02 (use a
mocked route in e2e if 02 is not merged).

**Read first:** handoff `README.md` section 6; `web/src/nodes/Fields.tsx`,
`NodeView.tsx`; the plugin tests at the end of `web/tests/e2e/canvas.spec.ts`.

## Build

1. **Select with options from the node.** A field with
   `options: {call: "models"}` calls `callNode(machine, id, "models")` when the
   select opens (and once on mount if a value is set), expects `string[]` or
   `{value,label}[]`, shows a loading and an error state inside the select, and
   keeps the stored value selectable even when the list does not contain it.
   Replace the `shortcut:` fallback in `Select`.
2. **`path` widget.** A text box plus a Browse button opening a folder list
   served by the node's machine: `callNode(machine, id, "browse", {path})` →
   `{path, parent, entries: [{name, dir}]}`. The dialog is a plain modal with
   keyboard support (Esc closes, Enter opens a folder, focus trapped). The
   server side of `browse` belongs to task 10; e2e uses a mocked route.
3. **Display widgets**, driven by the node's own `status` output when the type
   lists them as fields with `widget: rows` / `widget: gauge`: `rows` shows
   `{rows: [{label, value}]}`; `gauge` shows a 0–1 value with the existing
   `.meter` styles. They store nothing. Put the offer lookup in `graph.ts`
   (`data.state.outputs`).
4. **Node log.** When a node's status is `error` or `starting`, a "Show log"
   toggle fetches `GET /api/v1/m/{machine}/nodes/{id}/log` and shows the last
   lines in a scrollable monospace box (`nowheel` class so scrolling does not zoom).
5. **Secret fields.** After saving, a `secret` field shows as filled without
   echoing the value (the daemon will stop sending it in a later task; for now
   mask in the UI and never put it in a `title` or `aria-label`).
6. **Keyboard access** (a phase-1 leftover): rename with F2 on a selected node;
   the add menu reachable without a mouse (Enter on a focused output handle
   opens it at the node's right side); arrow keys move focus inside the menu.

Text in `i18n.ts`, both languages.

## Tests

- Unit tests for any pure helper added to `graph.ts`.
- e2e, one per item above, using the fake event stream and `page.route` mocks:
  options load and failure; browse dialog picks a folder and sends one PATCH;
  rows and gauge follow a `state` event; log appears on error; secret is masked;
  keyboard-only rename and add.
- Existing 20 e2e tests still pass.

## Out of scope

Custom iframes (04), terminal (09), screen (12).
