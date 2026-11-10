# 05 — Installing plugins from git

**Goal:** paste a git URL on the canvas; the plugin is installed on one
computer or on all of them. **Security task:** this makes a machine run code
from a URL.

**Needs:** 01. **Read first:** spec "Installing" and section 9.

## Build

1. `internal/plugin/install.go`
   ```go
   func (h *Host) Install(ctx context.Context, url, commit string) (Info, error)
   func (h *Host) Uninstall(name string) error
   ```
   - URL: `https://` only, no credentials in the URL, no whitespace or leading `-`.
   - Clone with the `git` CLI (through `proc.HideWindow`, never a shell) into a
     temp folder inside `<data>/plugins/.tmp-*`, with
     `-c protocol.file.allow=never -c core.symlinks=false --no-recurse-submodules --depth 1`
     (fetch the given commit when one is given), 2-minute timeout, and
     `GIT_TERMINAL_PROMPT=0` so it never waits for a password.
   - Validate with `plugin.Load`, reject a tree over 50 MiB or with a symlink,
     then rename to `<data>/plugins/<manifest name>/`. An existing plugin of that
     name is replaced only by an explicit update (`replace: true`).
   - Record `{url, commit}` in `<plugin>/.agenttree-source.json`; return the resolved full commit hash.
   - `git` missing → error "Install git to add plugins: <where to get it>".
2. Routes (local + `/m/{machine}/`): `POST /plugins {url, commit?, replace?}`,
   `DELETE /plugins/{name}`. **Loopback or same-user tailnet as usual; nothing new.**
3. Canvas: a "Plugins" button opening a panel per computer: installed plugins
   with version, source and commit; an install box. The confirm dialog states
   in plain words that the plugin runs with your rights on that computer, and
   shows the URL and commit. "Install on all computers" sends the same URL and
   the commit resolved by the first install to every online machine and lists
   the result per machine.
4. A node with status `plugin-missing`: when another machine has a plugin
   providing that type name (look in `state.types`), show "Install" on the node,
   which installs that plugin's recorded source on the node's machine.

## Tests

- Install from a local bare repo created by the test (allow `file://` only through a test-only option), valid and invalid manifests, name clash, oversize, symlink, bad URL forms, missing git (empty `PATH`).
- A failed install leaves no folder behind and the old version intact.
- e2e: the dialog shows URL and commit and needs a confirm; install-on-all sends one request per online machine with the same commit.

## Out of scope

Updates notification, signing, a marketplace. zip download.
