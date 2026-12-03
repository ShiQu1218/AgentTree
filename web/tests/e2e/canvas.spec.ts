import { expect, test, type Locator, type Page, type Request } from "@playwright/test";

// These tests use this computer's own canvas, which the daemon reports as the loopback viewer;
// a test that serves its own answer registers it later, and later routes take precedence.
test.beforeEach(async ({ page }) => {
  await page.route("**/api/v1/local/info", (route) => route.fulfill({ json: { loopback: true } }));
});

interface Machine {
  id: string;
  name: string;
  dnsName: string;
  os: string;
  state: string;
  self: boolean;
  version: string;
  protocol: number;
  lastSeen?: string;
}

function machine(id: string, over: Partial<Machine> = {}): Machine {
  return { id, name: `host-${id}`, dnsName: `${id}.example.ts.net`, os: "linux", state: "online", self: false, version: "test", protocol: 1, ...over };
}

function computer(y: number) {
  return { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y } };
}

function load(machineId: string, y: number) {
  return { id: "aaaa", type: "load", title: "Load", fields: {}, inputs: { host: [{ machine: machineId, node: "computer", port: "host" }] }, position: { x: 340, y } };
}

const twoMachines = [
  { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta" })] },
  { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
  { type: "snapshot", machine: "nB", data: { nodes: [computer(220), load("nB", 220)] } },
];

/** Waits until the initial fit-view has stopped moving the canvas, so positions read from the page stay put. */
async function settled(page: Page): Promise<void> {
  const transform = () => page.locator(".react-flow__viewport").evaluate((el) => getComputedStyle(el).transform);
  let last = "";
  await expect.poll(async () => { const now = await transform(); const still = now === last; last = now; return still; }, { intervals: [100] }).toBe(true);
}

/** Permissions sit in a folded section at the foot of a Computer node; this unfolds it. */
async function openSharing(node: Locator): Promise<void> {
  await node.getByText("Sharing & access", { exact: true }).click();
}

/** Replaces the event stream with one the test controls through window.__emit. */
async function open(page: Page, events: unknown[]): Promise<void> {
  await page.addInitScript((initial) => {
    type Listener = (message: { data: string }) => void;
    const sources: FakeSource[] = [];
    class FakeSource {
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      private listeners: Record<string, Listener[]> = {};
      constructor() {
        sources.push(this);
        setTimeout(() => {
          this.onopen?.();
          for (const event of initial as { type: string }[]) this.emit(event);
        }, 0);
      }
      addEventListener(type: string, listener: Listener) {
        (this.listeners[type] ??= []).push(listener);
      }
      emit(event: { type: string }) {
        for (const listener of this.listeners[event.type] ?? []) listener({ data: JSON.stringify(event) });
      }
      close() {}
    }
    const w = window as unknown as Record<string, unknown>;
    w.EventSource = FakeSource;
    w.__emit = (event: { type: string }) => sources.forEach((s) => s.emit(event));
    w.__drop = () => sources.forEach((s) => s.onerror?.());
    w.__reopen = () => sources.forEach((s) => s.onopen?.());
  }, events);
  await page.goto("/");
}

function emit(page: Page, event: unknown): Promise<void> {
  return page.evaluate((e) => (window as unknown as { __emit: (e: unknown) => void }).__emit(e), event);
}

/** Records every write the canvas sends. */
function writes(page: Page): Request[] {
  const seen: Request[] = [];
  page.on("request", (request) => {
    if (request.url().includes("/api/v1/m/") && request.method() !== "GET") seen.push(request);
  });
  return seen;
}

async function dragFromHostHandle(page: Page, machineId: string, to: { x: number; y: number }): Promise<void> {
  const handle = page.locator(`[data-id="${machineId}/computer"] .react-flow__handle.source[data-handleid="host"]`);
  const box = await handle.boundingBox();
  if (!box) throw new Error("no host handle");
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(to.x, to.y, { steps: 12 });
  await page.mouse.up();
}

async function dragHostTo(page: Page, fromMachine: string, toNode: string): Promise<void> {
  const target = await page.locator(`[data-id="${toNode}"] .react-flow__handle.target`).boundingBox();
  if (!target) throw new Error("no target handle");
  await dragFromHostHandle(page, fromMachine, { x: target.x + target.width / 2, y: target.y + target.height / 2 });
}

const emptySpot = { x: 1100, y: 690 };

test("access settings are editable only on this computer", async ({ page }) => {
  let saved: unknown;
  await page.route("**/api/v1/m/*/access/settings", (route) => route.fulfill({ json: { allowAccess: "on", folders: [], allowRemotePluginInstall: false } }));
  await page.route("**/api/v1/local/access/settings", async (route) => {
    saved = route.request().postDataJSON();
    await route.fulfill({ json: saved });
  });
  await open(page, twoMachines);
  const local = page.locator('[data-id="nA/computer"]');
  const remote = page.locator('[data-id="nB/computer"]');
  const control = local.locator("select");
  // One section at a time: an unfolded node can reach under its neighbour.
  await openSharing(remote);
  await expect(remote.locator("select")).toBeDisabled();
  await expect(remote.getByRole("checkbox", { name: "Allow remote plugin install", exact: true })).toBeDisabled();
  await openSharing(remote);
  await openSharing(local);
  await expect(control).toBeEnabled();
  await local.getByRole("checkbox", { name: "Allow remote plugin install", exact: true }).check();
  await control.selectOption("folders");
  await local.locator("textarea").fill("C:\\allowed");
  await local.getByRole("button", { name: "Save access", exact: true }).click();
  await expect.poll(() => saved).toEqual({ allowAccess: "folders", folders: ["C:\\allowed"], allowRemotePluginInstall: true });
});

test("a refused access change shows the setting still in force", async ({ page }) => {
  await page.route("**/api/v1/m/*/access/settings", (route) => route.fulfill({ json: { allowAccess: "on", folders: [], allowRemotePluginInstall: false } }));
  await page.route("**/api/v1/local/access/settings", (route) => route.fulfill({ status: 403, json: { error: { code: "loopback_only", message: "Change that setting on that computer's own canvas." } } }));
  await open(page, twoMachines);
  const local = page.locator('[data-id="nA/computer"]');
  await openSharing(local);
  await local.locator("select").selectOption("off");
  // The server's reason, not a generic "could not be saved".
  await expect(local.getByRole("alert")).toHaveText("Change that setting on that computer's own canvas.");
  // Showing "Off" here would hide that remote shells are still allowed.
  await expect(local.locator("select")).toHaveValue("on");
  // click, not check: the refused change is undone before check() could confirm it.
  await local.getByRole("checkbox", { name: "Allow remote plugin install", exact: true }).click();
  await expect(local.getByRole("alert")).toBeVisible();
  await expect(local.getByRole("checkbox", { name: "Allow remote plugin install", exact: true })).not.toBeChecked();
});

test("a late reply to an older access change does not become the setting in force", async ({ page }) => {
  await page.route("**/api/v1/m/*/access/settings", (route) => route.fulfill({ json: { allowAccess: "on", folders: [], allowRemotePluginInstall: false } }));
  let puts = 0;
  let firstDone = false;
  await page.route("**/api/v1/local/access/settings", async (route) => {
    const n = ++puts;
    const body = route.request().postDataJSON();
    if (n === 1) {
      await new Promise((resolve) => setTimeout(resolve, 500));
      await route.fulfill({ json: body });
      firstDone = true;
    } else if (n === 2) await route.fulfill({ json: body });
    else await route.fulfill({ status: 403, json: { error: { message: "local only" } } });
  });
  await open(page, twoMachines);
  const local = page.locator('[data-id="nA/computer"]');
  await openSharing(local);
  await local.locator("select").selectOption("off");
  await local.locator("select").selectOption("folders");
  await expect.poll(() => firstDone).toBe(true);
  await local.getByRole("checkbox", { name: "Allow remote plugin install", exact: true }).click();
  await expect(local.getByRole("alert")).toBeVisible();
  // The newer save confirmed "folders"; the older reply arriving last must not win.
  await expect(local.locator("select")).toHaveValue("folders");
});

test("Save access appears only when there are folders to save", async ({ page }) => {
  await page.route("**/api/v1/m/*/access/settings", (route) => route.fulfill({ json: { allowAccess: "on", folders: [], allowRemotePluginInstall: false } }));
  await page.route("**/api/v1/local/access/settings", async (route) => route.fulfill({ json: route.request().postDataJSON() }));
  await open(page, twoMachines);
  const local = page.locator('[data-id="nA/computer"]');
  await openSharing(local);
  await expect(local.locator("select")).toHaveValue("on");
  // On and Off save as soon as they are picked, so a Save button there does nothing.
  await expect(local.getByRole("button", { name: "Save access", exact: true })).toHaveCount(0);
  await local.locator("select").selectOption("folders");
  await expect(local.getByRole("button", { name: "Save access", exact: true })).toBeVisible();
});

test("plugin installation requires confirmation showing URL and commit", async ({ page }) => {
  const commit = "a".repeat(40);
  const seen = writes(page);
  await page.route("**/api/v1/m/*/plugins", async (route) => {
    await route.fulfill({ json: route.request().method() === "GET" ? [] : { name: "test", source: { url: "https://example.com/test.git", commit } } });
  });
  await open(page, twoMachines);
  await page.getByRole("button", { name: "Plugins", exact: true }).click();
  const panel = page.getByRole("dialog");
  await panel.getByLabel("Git URL").fill("https://example.com/test.git");
  await panel.getByLabel("Commit", { exact: true }).fill(commit);
  await panel.getByRole("button", { name: "Install", exact: true }).click();
  await expect(panel).toContainText("with your rights");
  await expect(panel).toContainText("https://example.com/test.git");
  await expect(panel).toContainText(commit);
  expect(seen).toHaveLength(0);
  await panel.getByRole("button", { name: "Cancel", exact: true }).click();
  expect(seen).toHaveLength(0);
  await panel.getByRole("button", { name: "Install", exact: true }).click();
  await panel.getByRole("button", { name: "Confirm install", exact: true }).click();
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ url: "https://example.com/test.git", commit, replace: false });
});

test("settings sheets close from their header button", async ({ page }) => {
  await page.route("**/api/v1/m/*/plugins", (route) => route.fulfill({ json: [] }));
  await page.route("**/api/v1/local/cloudflare", (route) => route.fulfill({ json: { machine: "m-local-123", name: "alpha", configured: false, secretSet: false } }));
  await open(page, twoMachines);
  for (const name of ["Plugins", "Connection"]) {
    await page.getByRole("button", { name, exact: true }).click();
    const sheet = page.getByRole("dialog", { name });
    await expect(sheet).toBeVisible();
    await sheet.getByRole("banner").getByRole("button", { name: "Close", exact: true }).click();
    await expect(sheet).toBeHidden();
  }
});

test("plugins panel refetches only when the selected computer changes and clears a recovered error", async ({ page }) => {
  let lists = 0;
  await page.route("**/api/v1/m/nA/plugins", async (route) => {
    lists++;
    if (lists === 1) await route.fulfill({ status: 502, json: { error: { message: "alpha is unreachable" } } });
    else await route.fulfill({ json: [{ name: "kept", version: "1", types: [] }] });
  });
  await open(page, twoMachines);
  await page.getByRole("button", { name: "Plugins", exact: true }).click();
  const panel = page.getByRole("dialog");
  await expect(panel.getByRole("alert")).toHaveText("alpha is unreachable");
  // Another computer going offline must not reload this computer's list.
  await emit(page, { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta", state: "offline" })] });
  await page.waitForTimeout(200);
  expect(lists).toBe(1);
  await emit(page, { type: "machines", data: [machine("nA", { self: true, name: "alpha", state: "offline" }), machine("nB", { name: "beta", state: "offline" })] });
  await emit(page, { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta", state: "offline" })] });
  await expect(panel).toContainText("kept 1");
  await expect(panel.getByRole("alert")).toHaveCount(0);
});

test("install on all pins the resolved commit and skips offline machines", async ({ page }) => {
  const commit = "b".repeat(40);
  const seen = writes(page);
  await page.route("**/api/v1/m/*/plugins", async (route) => {
    if (route.request().method() === "POST" && route.request().url().includes("/nB/")) {
      await route.fulfill({ status: 400, json: { error: { message: "Git download failed" } } });
      return;
    }
    await route.fulfill({ json: route.request().method() === "GET" ? [] : { name: "test", source: { url: "https://example.com/test.git", commit } } });
  });
  await open(page, [{ type: "machines", data: [machine("nA", { self: true }), machine("nB"), machine("nC", { state: "offline" }), machine("nD")] }]);
  await page.getByRole("button", { name: "Plugins", exact: true }).click();
  const panel = page.getByRole("dialog");
  await panel.getByLabel("Git URL").fill("https://example.com/test.git");
  await panel.getByRole("button", { name: "Install on all computers", exact: true }).click();
  expect(seen).toHaveLength(0);
  await panel.getByRole("button", { name: "Confirm install", exact: true }).click();
  await expect.poll(() => seen.length).toBe(3);
  expect(seen.map((r) => new URL(r.url()).pathname)).toEqual(["/api/v1/m/nA/plugins", "/api/v1/m/nB/plugins", "/api/v1/m/nD/plugins"]);
  expect(seen[0].postDataJSON().commit).toBe("");
  expect(seen[1].postDataJSON().commit).toBe(commit);
  expect(seen[2].postDataJSON().commit).toBe(commit);
  await expect(panel).toContainText(`host-nA · Installed ${commit}`);
  await expect(panel).toContainText("host-nB · Git download failed");
  await expect(panel).toContainText(`host-nD · Installed ${commit}`);
});

test("missing plugin installs a recorded source on the node owner", async ({ page }) => {
  const commit = "c".repeat(40);
  const source = { url: "https://example.com/test.git", commit };
  const seen = writes(page);
  await page.route("**/api/v1/m/*/plugins", async (route) => {
    if (route.request().url().includes("/nBroken/")) {
      await route.fulfill({ status: 502, json: { error: { message: "Offline" } } });
      return;
    }
    await route.fulfill({ json: route.request().method() === "GET" ? [{ name: "test", version: "1", types: ["test.node"], source }] : { name: "test", source } });
  });
  await open(page, [
    { type: "machines", data: [machine("nBroken"), machine("nA", { self: true }), machine("nB")] },
    { type: "snapshot", machine: "nBroken", data: { nodes: [], types: [{ name: "test.node", title: "Test", plugin: "test" }] } },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)], types: [{ name: "test.node", title: "Test", plugin: "test" }] } },
    { type: "snapshot", machine: "nB", data: { nodes: [{ ...load("nB", 0), type: "test.node" }], types: [], states: { aaaa: { outputs: {}, status: { state: "plugin-missing" } } } } },
  ]);
  await page.locator('[data-id="nB/aaaa"]').getByRole("button", { name: "Install", exact: true }).click();
  const panel = page.getByRole("dialog");
  await expect(panel).toContainText(commit);
  expect(seen).toHaveLength(0);
  await panel.getByRole("button", { name: "Confirm install", exact: true }).click();
  await expect.poll(() => seen.length).toBe(1);
  expect(new URL(seen[0].url()).pathname).toBe("/api/v1/m/nB/plugins");
  expect(seen[0].postDataJSON()).toEqual({ ...source, replace: false });
});

test("all-machine install stops when the first commit cannot be resolved", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/*/plugins", async (route) => {
    if (route.request().method() === "GET") await route.fulfill({ json: [] });
    else await route.fulfill({ status: 400, json: { error: { message: "Git download failed" } } });
  });
  await open(page, twoMachines);
  await page.getByRole("button", { name: "Plugins", exact: true }).click();
  const panel = page.getByRole("dialog");
  await panel.getByLabel("Git URL").fill("https://example.com/test.git");
  await panel.getByRole("button", { name: "Install on all computers", exact: true }).click();
  await panel.getByRole("button", { name: "Confirm install", exact: true }).click();
  await expect(panel).toContainText("Git download failed");
  await expect(panel).toContainText("beta · Skipped because the first computer could not resolve a commit.");
  expect(seen).toHaveLength(1);
});

test("shows one computer node per machine", async ({ page }) => {
  await open(page, twoMachines);
  await expect(page.getByTestId("node-computer")).toHaveCount(2);
  await expect(page.getByTestId("node-load")).toHaveCount(1);
  await expect(page.locator(".react-flow__edge")).toHaveCount(1);
});

test("a load node shows live metrics and marks missing ones", async ({ page }) => {
  await open(page, twoMachines);
  await expect(page.getByTestId("metric-cpu")).toContainText("Not available");
  await emit(page, {
    type: "metrics",
    machine: "nB",
    data: { cpuPercent: 37.2, memoryUsedBytes: 1610612736, memoryTotalBytes: 34359738368, gpu: null },
  });
  await expect(page.getByTestId("metric-cpu")).toContainText("37%");
  await expect(page.getByTestId("metric-memory")).toContainText("1.5 GB");
  await expect(page.getByTestId("metric-memory")).toContainText("32.0 GB");
  await expect(page.getByTestId("metric-gpu")).toContainText("Not available");
  await expect(page.getByTestId("metric-vram")).toContainText("Not available");
});

test("nodes of an offline machine are greyed out and cannot be deleted", async ({ page }) => {
  const seen = writes(page);
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
    { type: "snapshot", machine: "nB", data: { nodes: [computer(220), load("nB", 220)], stale: true } },
  ]);
  const offlineLoad = page.locator('[data-id="nB/aaaa"]');
  await expect(offlineLoad).toHaveClass(/offline/);
  await expect(page.locator('[data-id="nB/computer"]')).toHaveClass(/offline/);
  await expect(page.locator('[data-id="nA/computer"]')).not.toHaveClass(/offline/);
  await offlineLoad.click();
  await page.keyboard.press("Delete");
  await page.waitForTimeout(200);
  expect(seen).toHaveLength(0);
  await expect(offlineLoad).toBeVisible();
});

test("deleting a load node sends one delete and never offers it for a computer", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) => route.fulfill({ status: 204 }));
  await open(page, twoMachines);
  await page.locator('[data-id="nB/computer"]').click();
  await page.keyboard.press("Delete");
  await page.waitForTimeout(200);
  expect(seen).toHaveLength(0);
  await page.locator('[data-id="nB/aaaa"]').click();
  await page.keyboard.press("Delete");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].method()).toBe("DELETE");
});

test("Undo brings a deleted node back with its settings", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) => route.fulfill({ status: 204 }));
  await page.route("**/api/v1/m/nB/nodes", (route) => route.fulfill({ status: 201, json: { ...load("nB", 220), id: "bbbb" } }));
  await open(page, twoMachines);
  await page.locator('[data-id="nB/aaaa"]').click();
  await page.keyboard.press("Delete");
  const bar = page.getByTestId("undo-bar");
  await expect(bar).toContainText("Node deleted.");
  await bar.getByRole("button", { name: "Undo", exact: true }).click();
  await expect.poll(() => seen.length).toBe(2);
  expect(seen[1].method()).toBe("POST");
  const { id: _id, ...original } = load("nB", 220);
  expect(seen[1].postDataJSON()).toEqual(original);
  await expect(bar).toHaveCount(0);
});

test("the undo offer expires while the canvas keeps updating", async ({ page }) => {
  await page.clock.install();
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) => route.fulfill({ status: 204 }));
  await open(page, twoMachines);
  await page.locator('[data-id="nB/aaaa"]').click();
  await page.keyboard.press("Delete");
  const bar = page.getByTestId("undo-bar");
  await expect(bar).toBeVisible();
  // Metrics arrive every second; each one must not restart the 10 s offer.
  for (let second = 0; second < 11; second++) {
    await emit(page, { type: "metrics", machine: "nB", data: { cpuPercent: second, memoryUsedBytes: 1, memoryTotalBytes: 2, gpu: null } });
    await page.clock.runFor(1000);
  }
  await expect(bar).toHaveCount(0);
});

test("Ctrl+Z undoes a delete and rewires the nodes that used it", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes/en", (route) => route.fulfill({ status: 204 }));
  await page.route("**/api/v1/m/nB/nodes", (route) => route.fulfill({ status: 201, json: { ...hosted("nB", "e2", "test.engine", 340, 260) } }));
  await page.route("**/api/v1/m/nA/nodes/ag", (route) => route.fulfill({ json: hosted("nA", "ag", "test.agent", 700, 0, route.request().postDataJSON().inputs) }));
  await open(page, plugins({ model: [wire] }));
  // The header, not the middle: a click there would land in one of the engine's fields.
  await page.locator('[data-id="nB/en"] header').click();
  await page.keyboard.press("Delete");
  await expect(page.getByTestId("undo-bar")).toBeVisible();
  await page.keyboard.press("Control+z");
  await expect.poll(() => seen.length).toBe(4);
  // Deleting first unwires the agent on the other computer; undo wires it to the new copy.
  expect(seen.map((r) => `${r.method()} ${new URL(r.url()).pathname}`)).toEqual(["PATCH /api/v1/m/nA/nodes/ag", "DELETE /api/v1/m/nB/nodes/en", "POST /api/v1/m/nB/nodes", "PATCH /api/v1/m/nA/nodes/ag"]);
  expect(seen[3].postDataJSON()).toEqual({ inputs: { model: [{ ...wire, node: "e2" }] } });
});

test("dragging from a computer to empty canvas adds a load node on that computer", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes", (route) =>
    route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ ...load("nB", 400), id: "bbbb" }) }),
  );
  await open(page, twoMachines);
  await dragFromHostHandle(page, "nB", emptySpot);
  await page.getByRole("menuitem", { name: "Load" }).click();
  await expect.poll(() => seen.length).toBe(1);
  expect(new URL(seen[0].url()).pathname).toBe("/api/v1/m/nB/nodes");
  const body = seen[0].postDataJSON();
  expect(body.type).toBe("load");
  expect(body.inputs.host).toEqual([{ machine: "nB", node: "computer", port: "host" }]);
  expect(Number.isFinite(body.position.x) && Number.isFinite(body.position.y)).toBe(true);
  await expect(page.getByRole("menu")).toHaveCount(0);
});

test("moving a load node creates it on the new computer, then deletes the old one", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nA/nodes", (route) =>
    route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ ...load("nA", 220), id: "cccc" }) }),
  );
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) => route.fulfill({ status: 204 }));
  await open(page, twoMachines);
  await dragHostTo(page, "nA", "nB/aaaa");
  await expect.poll(() => seen.length).toBe(2);
  expect(seen.map((r) => `${r.method()} ${new URL(r.url()).pathname}`)).toEqual(["POST /api/v1/m/nA/nodes", "DELETE /api/v1/m/nB/nodes/aaaa"]);
  expect(seen[0].postDataJSON().inputs.host).toEqual([{ machine: "nA", node: "computer", port: "host" }]);
});

test("a move whose delete fails removes the new copy instead of leaving two", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nA/nodes", (route) =>
    route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ ...load("nA", 220), id: "cccc" }) }),
  );
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) =>
    route.fulfill({ status: 502, contentType: "application/json", body: JSON.stringify({ error: { code: "offline", message: "Computer is offline" } }) }),
  );
  await page.route("**/api/v1/m/nA/nodes/cccc", (route) => route.fulfill({ status: 204 }));
  await open(page, twoMachines);
  await dragHostTo(page, "nA", "nB/aaaa");
  await expect.poll(() => seen.length).toBe(3);
  expect(`${seen[2].method()} ${new URL(seen[2].url()).pathname}`).toBe("DELETE /api/v1/m/nA/nodes/cccc");
  await expect(page.getByTestId("error-bar")).toContainText("Computer is offline");
});

test("a failed request shows the server's message", async ({ page }) => {
  await page.route("**/api/v1/m/nB/nodes", (route) =>
    route.fulfill({ status: 502, contentType: "application/json", body: JSON.stringify({ error: { code: "offline", message: "Computer is offline" } }) }),
  );
  await open(page, twoMachines);
  await dragFromHostHandle(page, "nB", emptySpot);
  await page.getByRole("menuitem", { name: "Load" }).click();
  await expect(page.getByTestId("error-bar")).toContainText("Computer is offline");
  await page.getByRole("button", { name: "Dismiss" }).click();
  await expect(page.getByTestId("error-bar")).toHaveCount(0);
});

test("renaming a node sends the new title", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ ...load("nB", 220), title: "GPU box" }) }),
  );
  await open(page, twoMachines);
  await page.locator('[data-id="nB/aaaa"]').getByText("Load", { exact: true }).dblclick();
  const input = page.getByRole("textbox", { name: "Name" });
  await input.fill("GPU box");
  await input.press("Enter");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].method()).toBe("PATCH");
  expect(seen[0].postDataJSON()).toEqual({ title: "GPU box" });
  await expect(page.locator('[data-id="nB/aaaa"]')).toContainText("GPU box");
});

test("the language switch changes the interface language and remembers it", async ({ page }) => {
  await open(page, twoMachines);
  await expect(page.getByRole("button", { name: "Plugins", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "中文", exact: true }).click();
  await expect(page.getByRole("button", { name: "插件", exact: true })).toBeVisible();
  await expect(page.locator("html")).toHaveAttribute("lang", "zh-Hant");
  await page.reload();
  await expect(page.getByRole("button", { name: "插件", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "English", exact: true }).click();
  await expect(page.getByRole("button", { name: "Plugins", exact: true })).toBeVisible();
  await expect(page.locator("html")).toHaveAttribute("lang", "en");
});

test("a canvas with only this computer explains how to add another", async ({ page }) => {
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
  ]);
  const card = page.getByRole("region", { name: "Add another computer" });
  await expect(card).toContainText("same Tailscale account");
  await expect(card).toContainText("irm https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.ps1 | iex");
  await expect(card).toContainText("curl -fsSL https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.sh | sh");
  // Adding a node means the person is building, so the card gets out of the way.
  await emit(page, { type: "node", machine: "nA", data: { node: load("nA", 0) } });
  await expect(card).toHaveCount(0);
  await emit(page, { type: "node.deleted", machine: "nA", data: { id: "aaaa" } });
  await expect(card).toBeVisible();
  // A second computer appearing is the goal, so the card goes away.
  await emit(page, { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta" })] });
  await expect(card).toHaveCount(0);
});

test("the add-computer card can be dismissed for good", async ({ page }) => {
  const alone = [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
  ];
  await open(page, alone);
  await page.getByRole("region", { name: "Add another computer" }).getByRole("button", { name: "Close", exact: true }).click();
  await expect(page.getByRole("region", { name: "Add another computer" })).toHaveCount(0);
  await page.reload();
  await expect(page.locator('[data-id="nA/computer"]')).toBeVisible();
  await expect(page.getByRole("region", { name: "Add another computer" })).toHaveCount(0);
});

test("typing in the add-node menu narrows it", async ({ page }) => {
  await open(page, twoMachines);
  // The hint lives behind the help button once the canvas holds more than computers.
  await expect(page.getByText(/^Right-click the canvas to add a node\./)).toHaveCount(0);
  await page.getByRole("button", { name: "How to use the canvas", exact: true }).click();
  await expect(page.getByText(/^Right-click the canvas to add a node\./)).toBeVisible();
  await page.mouse.click(emptySpot.x, emptySpot.y, { button: "right" });
  const menu = page.getByRole("menu", { name: "Add a node" });
  await expect(menu.getByRole("menuitem", { name: "Load" }).first()).toBeVisible();
  const filter = menu.getByRole("textbox", { name: "Filter" });
  await expect(filter).toBeFocused();
  await page.keyboard.type("term");
  await expect(filter).toHaveValue("term");
  await expect(menu.getByRole("menuitem")).toHaveText(["Terminal", "Terminal"]);
  await page.keyboard.type("x");
  await expect(menu).toContainText("Nothing matches.");
  await page.keyboard.press("Backspace");
  await expect(menu.getByRole("menuitem")).toHaveCount(2);
  // Typing on an item goes back to the filter.
  await page.keyboard.press("ArrowDown");
  await expect(menu.getByRole("menuitem").first()).toBeFocused();
  await page.keyboard.type("x");
  await expect(filter).toBeFocused();
  await expect(filter).toHaveValue("termx");
  await page.keyboard.press("Backspace");
  // Escape clears the filter first, then closes the menu.
  await page.keyboard.press("Escape");
  await expect(filter).toHaveValue("");
  await expect(menu.getByRole("menuitem", { name: "Load" }).first()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
});

test("Enter in the add-node filter adds the first match", async ({ page }) => {
  await open(page, twoMachines);
  const seen = writes(page);
  await expect(page.getByTestId("node-computer")).toHaveCount(2);
  await page.mouse.click(emptySpot.x, emptySpot.y, { button: "right" });
  await page.keyboard.type("term");
  await page.keyboard.press("Enter");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toMatchObject({ type: "terminal" });
});

test("the first fit of the canvas does not close a menu opened before it", async ({ page }) => {
  // The canvas is empty when the menu opens, so the initial fit-view runs while it is showing.
  await open(page, []);
  await page.locator(".react-flow__pane").click({ button: "right", position: emptySpot });
  await expect(page.getByRole("menu")).toContainText("No computer is online");
  const viewport = page.locator(".react-flow__viewport");
  const before = await viewport.evaluate((el) => getComputedStyle(el).transform);
  for (const event of twoMachines) await emit(page, event);
  await expect(page.getByTestId("node-computer")).toHaveCount(2);
  // The fit has run only once the canvas has moved.
  await expect.poll(() => viewport.evaluate((el) => getComputedStyle(el).transform)).not.toBe(before);
  await settled(page);
  await expect(page.getByRole("menu")).toBeVisible();
});

test("an offline computer says when it was last seen", async ({ page }) => {
  const fiveMinutesAgo = new Date(Date.now() - 5 * 60_000).toISOString();
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta", state: "offline", lastSeen: fiveMinutesAgo })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
    { type: "snapshot", machine: "nB", data: { nodes: [computer(220)] } },
  ]);
  await expect(page.locator('[data-id="nB/computer"]')).toContainText("Offline · last seen 5 minutes ago");
  await expect(page.locator('[data-id="nA/computer"]')).not.toContainText("last seen");
});

async function expectNoOverlappingPorts(page: Page, ids: string[]): Promise<void> {
  for (const id of ids) {
    const node = page.locator(`[data-id="${id}"]`);
    await expect(node).toBeVisible();
    const boxes = await node.locator(".react-flow__handle").evaluateAll((handles) => handles.map((h) => {
      const r = h.getBoundingClientRect();
      return { id: h.getAttribute("data-handleid"), left: r.left, right: r.right, top: r.top, bottom: r.bottom };
    }));
    for (const [i, a] of boxes.entries()) {
      for (const b of boxes.slice(i + 1)) {
        const overlap = a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
        expect(overlap, `${id}: ${a.id} overlaps ${b.id}`).toBe(false);
      }
    }
  }
}

test("ports do not overlap on a short offline computer", async ({ page }) => {
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta", state: "offline" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
    { type: "snapshot", machine: "nB", data: { nodes: [computer(300)] } },
  ]);
  await expectNoOverlappingPorts(page, ["nB/computer", "nA/computer"]);
});

test("ports do not overlap on hosted nodes with inputs", async ({ page }) => {
  await open(page, plugins({ model: [wire] }));
  await expectNoOverlappingPorts(page, ["nA/ag", "nB/en"]);
});

test("Tab skips host wires and reaches a removable wire by its nodes' names", async ({ page }) => {
  await open(page, plugins({ model: [wire] }));
  await expect(page.locator('[data-id="nA/ag"]')).toBeVisible();
  const focused: string[] = [];
  for (let i = 0; i < 4; i++) {
    await page.keyboard.press("Tab");
    focused.push(await page.evaluate(() => document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.tagName ?? ""));
  }
  // The engine-to-agent wire comes first; the host wires of the three nodes are skipped.
  expect(focused[0]).toBe("Engine → Agent: model");
  expect(focused.filter((label) => label.includes("host"))).toEqual([]);
});

test("computers sharing a name are told apart by DNS name", async ({ page }) => {
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
    { type: "snapshot", machine: "nB", data: { nodes: [computer(220)] } },
  ]);
  await expect(page.getByText("nA.example.ts.net")).toBeVisible();
  await expect(page.getByText("nB.example.ts.net")).toBeVisible();
});

test("an incompatible computer says which side must update", async ({ page }) => {
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, protocol: 1 }), machine("nB", { state: "incompatible", protocol: 2 })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
    { type: "snapshot", machine: "nB", data: { nodes: [computer(220)] } },
  ]);
  await expect(page.locator('[data-id="nB/computer"]')).toContainText("Update AgentTree on this computer");
});

test("a dropped connection shows a reconnecting notice", async ({ page }) => {
  await open(page, twoMachines);
  await expect(page.getByTestId("node-computer")).toHaveCount(2);
  await page.evaluate(() => (window as unknown as { __drop: () => void }).__drop());
  await expect(page.getByRole("status")).toContainText("Reconnecting");
});

test.describe("in Traditional Chinese", () => {
  test.use({ locale: "zh-TW" });

  test("the add menu is translated", async ({ page }) => {
    await open(page, twoMachines);
    await settled(page);
    await dragFromHostHandle(page, "nB", emptySpot);
    await expect(page.getByRole("menuitem", { name: "負載" })).toBeVisible();
  });

  test("the add-node filter narrows on committed IME text, not on the composition", async ({ page }) => {
    await open(page, twoMachines);
    await expect(page.getByTestId("node-computer")).toHaveCount(2);
    await settled(page);
    await page.mouse.click(emptySpot.x, emptySpot.y, { button: "right" });
    const menu = page.getByRole("menu");
    const filter = menu.getByRole("textbox", { name: "篩選" });
    await expect(filter).toBeFocused();
    const cdp = await page.context().newCDPSession(page);
    // Zhuyin keys in progress: shown in the box, but the menu is not narrowed by them.
    await cdp.send("Input.imeSetComposition", { text: "ㄓㄨㄥ", selectionStart: 3, selectionEnd: 3 });
    await expect(filter).toHaveValue("ㄓㄨㄥ");
    await expect(menu.getByRole("menuitem", { name: "負載" }).first()).toBeVisible();
    // Enter that commits a composition is not a menu command.
    await filter.dispatchEvent("keydown", { key: "Enter", isComposing: true, bubbles: true });
    await filter.dispatchEvent("keydown", { key: "Escape", isComposing: true, bubbles: true });
    await expect(filter).toHaveValue("ㄓㄨㄥ");
    await cdp.send("Input.insertText", { text: "終端" });
    await expect(filter).toHaveValue("終端");
    await expect(menu.getByRole("menuitem")).toHaveText(["終端機", "終端機"]);
  });
});

// Plugin nodes: drawn from their type alone, with no code written for them.

const engineType = {
  name: "test.engine",
  title: "Engine",
  plugin: "test",
  inputs: [{ name: "host", type: "host" }],
  outputs: [{ name: "llm", type: "llm" }],
  fields: [
    { name: "enabled", widget: "toggle", default: false },
    { name: "model", widget: "select", options: ["m1", "m2"] },
    { name: "context", widget: "number", default: 64000 },
  ],
};
const agentType = {
  name: "test.agent",
  title: "Agent",
  plugin: "test",
  inputs: [
    { name: "host", type: "host" },
    { name: "model", type: "llm" },
  ],
  outputs: [{ name: "session", type: "session" }],
  fields: [],
};
const builtins = [
  { name: "computer", title: "Computer", face: "computer", inputs: [], outputs: [{ name: "host", type: "host" }], fields: [] },
  { name: "load", title: "Load", face: "load", inputs: [{ name: "host", type: "host" }], outputs: [], fields: [] },
];

function hosted(machineId: string, id: string, type: string, x: number, y: number, inputs: Record<string, unknown> = {}) {
  return { id, type, title: type === "test.engine" ? "Engine" : "Agent", fields: {}, inputs: { host: [{ machine: machineId, node: "computer", port: "host" }], ...inputs }, position: { x, y } };
}

const wire = { machine: "nB", node: "en", port: "llm" };

function plugins(agentInputs: Record<string, unknown> = {}, typesOnB: unknown[] = [...builtins, engineType]) {
  return [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0), hosted("nA", "ag", "test.agent", 700, 0, agentInputs)], types: [...builtins, agentType], states: {} } },
    {
      type: "snapshot",
      machine: "nB",
      data: {
        nodes: [computer(260), hosted("nB", "en", "test.engine", 340, 260)],
        types: typesOnB,
        states: { en: { outputs: {}, status: { state: "error", message: "lms is not installed" } } },
      },
    },
  ];
}

async function echoPatch(page: Page, path: string, node: unknown): Promise<void> {
  await page.route(path, (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(node) }));
}

test("a plugin node shows its ports, fields and status", async ({ page }) => {
  await open(page, plugins());
  const engine = page.locator('[data-id="nB/en"]');
  await expect(engine.getByTestId("node-plugin")).toContainText("llm");
  await expect(engine.getByRole("checkbox", { name: "enabled" })).not.toBeChecked();
  await expect(engine.getByRole("spinbutton", { name: "context" })).toHaveValue("64000");
  await expect(engine.getByTestId("node-status")).toContainText("lms is not installed");
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: {}, status: { state: "ok" } } } });
  await expect(engine.getByTestId("node-status")).toHaveCount(0);
});

test("editing a field sends only that field", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nB/nodes/en", { ...hosted("nB", "en", "test.engine", 340, 260), fields: { model: "m2" } });
  await open(page, plugins());
  const engine = page.locator('[data-id="nB/en"]');
  await engine.getByRole("combobox", { name: "model" }).selectOption("m2");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].method()).toBe("PATCH");
  expect(seen[0].postDataJSON()).toEqual({ fields: { model: "m2" } });
  await expect(engine.getByRole("combobox", { name: "model" })).toHaveValue("m2");

  await engine.getByRole("spinbutton", { name: "context" }).fill("8000");
  await engine.getByRole("spinbutton", { name: "context" }).press("Enter");
  await expect.poll(() => seen.length).toBe(2);
  expect(seen[1].postDataJSON()).toEqual({ fields: { context: 8000 } });
  await expect(page.locator('[data-id="nB/en"]')).toHaveCount(1); // typing did not delete the node
});

test("status view reads the remote source port and follows state events", async ({ page }) => {
  const statusType = { name: "status", title: "Status view", face: "status", inputs: [{ name: "status", type: "status" }], outputs: [], fields: [] };
  const view = { id: "view", type: "status", title: "Status view", fields: {}, inputs: { status: [{ machine: "nB", node: "en", port: "progress" }] }, position: { x: 700, y: 0 } };
  const value = (speed: number) => ({ outputs: { progress: { type: "status", value: { rows: [{ label: "Model", value: "remote-model" }, { label: "Speed", value: speed }] } } }, status: { state: "ok" } });
  const seen = writes(page);
  await open(page, [
    ...plugins({}, [...builtins, { ...engineType, outputs: [...engineType.outputs, { name: "progress", type: "status" }] }]),
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0), view], types: [...builtins, statusType], states: { view: { outputs: { status: { type: "status", value: { rows: [{ label: "Wrong", value: "own-state" }] } } }, status: { state: "ok" } } } } },
    { type: "state", machine: "nB", data: { id: "en", state: value(12) } },
  ]);
  const face = page.locator('[data-id="nA/view"]');
  await expect(face).toContainText("remote-model");
  await expect(face.locator("dd").last()).toHaveText("12");
  await expect(face).not.toContainText("own-state");
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: value(42) } });
  await expect(face.locator("dd").last()).toHaveText("42");
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: {}, status: { state: "starting" } } } });
  await expect(face).toContainText("Not available");
  await expect(face).not.toContainText("remote-model");
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: value(24) } });
  await emit(page, { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] });
  await expect(face).toContainText("Not available");
  await expect(face).not.toContainText("remote-model");
  await emit(page, { type: "node", machine: "nA", data: { node: { ...view, inputs: {} } } });
  await expect(face).toContainText("Connect a status output");
  expect(seen).toHaveLength(0);
});

test("model changes count local, remote and offline wires and respect cancellation", async ({ page }) => {
  const seen = writes(page);
  const engine = { ...hosted("nB", "en", "test.engine", 340, 260), fields: { model: "m1" } };
  await echoPatch(page, "**/api/v1/m/nB/nodes/en", { ...engine, fields: { model: "m2" } });
  await open(page, [
    ...plugins({ model: [wire] }),
    { type: "node", machine: "nB", data: { node: engine } },
    { type: "node", machine: "nB", data: { node: hosted("nB", "local", "test.agent", 700, 260, { model: [wire] }) } },
    { type: "machines", data: [machine("nA", { self: true }), machine("nB"), machine("nC", { state: "offline" })] },
    { type: "snapshot", machine: "nC", data: { nodes: [computer(520), hosted("nC", "remote", "test.agent", 700, 520, { model: [wire] })], types: [...builtins, agentType], stale: true } },
  ]);
  const select = page.locator('[data-id="nB/en"]').getByRole("combobox", { name: "model" });
  page.once("dialog", async (dialog) => {
    expect(dialog.type()).toBe("confirm");
    expect(dialog.message()).toContain("3 LLM wire(s)");
    await dialog.dismiss();
  });
  await select.selectOption("m2");
  await expect(select).toHaveValue("m1");
  expect(seen).toHaveLength(0);
  page.once("dialog", async (dialog) => { await dialog.accept(); });
  await select.selectOption("m2");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ fields: { model: "m2" } });
  await expect(select).toHaveValue("m2");
});

test("unused engines and non-model fields do not ask for model confirmation", async ({ page }) => {
  const dialogs: string[] = [];
  page.on("dialog", async (dialog) => { dialogs.push(dialog.message()); await dialog.dismiss(); });
  const seen = writes(page);
  const engine = hosted("nB", "en", "test.engine", 340, 260);
  await page.route("**/api/v1/m/nB/nodes/en", (route) => route.fulfill({ json: { ...engine, fields: route.request().postDataJSON().fields } }));
  await open(page, plugins());
  const face = page.locator('[data-id="nB/en"]');
  await face.getByRole("combobox", { name: "model" }).selectOption("m2");
  await expect.poll(() => seen.length).toBe(1);
  await emit(page, { type: "node", machine: "nA", data: { node: hosted("nA", "ag", "test.agent", 700, 0, { model: [wire] }) } });
  await face.getByRole("spinbutton", { name: "context" }).fill("8000");
  await face.getByRole("spinbutton", { name: "context" }).press("Enter");
  await expect.poll(() => seen.length).toBe(2);
  expect(dialogs).toEqual([]);
});

test("resetting an in-use model to the same default does not confirm", async ({ page }) => {
  const dialogs: string[] = [];
  page.on("dialog", async (dialog) => { dialogs.push(dialog.message()); await dialog.dismiss(); });
  const seen = writes(page);
  const type = { ...engineType, fields: engineType.fields.map((field) => field.name === "model" ? { ...field, default: "m1" } : field) };
  const engine = { ...hosted("nB", "en", "test.engine", 340, 260), fields: { model: "m1" } };
  await echoPatch(page, "**/api/v1/m/nB/nodes/en", { ...engine, fields: {} });
  await open(page, [...plugins({ model: [wire] }, [...builtins, type]), { type: "node", machine: "nB", data: { node: engine } }]);
  const select = page.locator('[data-id="nB/en"]').getByRole("combobox", { name: "model" });
  await select.selectOption("");
  await expect.poll(() => seen.length).toBe(1);
  await expect(select).toHaveValue("m1");
  expect(dialogs).toEqual([]);
});

test("adding a status view stores it on the source machine without a host wire", async ({ page }) => {
  const statusType = { name: "status", title: "Status view", face: "status", inputs: [{ name: "status", type: "status" }], outputs: [], fields: [] };
  const engine = { ...engineType, outputs: [...engineType.outputs, { name: "status", type: "status" }] };
  const ref = { machine: "nB", node: "en", port: "status" };
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes", (route) => route.fulfill({ json: { id: "view", fields: {}, ...route.request().postDataJSON() } }));
  await open(page, plugins({}, [...builtins, engine, statusType]));
  await dragPort(page, "nB/en", "status", emptySpot);
  await page.getByRole("menuitem", { name: "Status view", exact: true }).click();
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].url()).toContain("/m/nB/nodes");
  expect(seen[0].postDataJSON()).toMatchObject({ type: "status", inputs: { status: [ref] } });
  expect(seen[0].postDataJSON().inputs.host).toBeUndefined();
  await expect(page.locator('[data-id="nB/view"]')).toBeVisible();
});

async function centerOf(page: Page, node: string, port: string): Promise<{ x: number; y: number }> {
  const box = await page.locator(`[data-id="${node}"] .react-flow__handle[data-handleid="${port}"]`).boundingBox();
  if (!box) throw new Error(`no handle ${node}:${port}`);
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}

async function dragPort(page: Page, fromNode: string, fromPort: string, to: { x: number; y: number }): Promise<void> {
  const from = await centerOf(page, fromNode, fromPort);
  await page.mouse.move(from.x, from.y);
  await page.mouse.down();
  await page.mouse.move(to.x, to.y, { steps: 12 });
  await page.mouse.up();
}

test("wiring an output to an input of the same type stores the wire on the receiving node", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0, { model: [wire] }));
  await open(page, plugins());
  await expect(page.locator(".react-flow__edge")).toHaveCount(2);
  await dragPort(page, "nB/en", "llm", await centerOf(page, "nA/ag", "model"));
  await expect.poll(() => seen.length).toBe(1);
  expect(`${seen[0].method()} ${new URL(seen[0].url()).pathname}`).toBe("PATCH /api/v1/m/nA/nodes/ag");
  expect(seen[0].postDataJSON()).toEqual({ inputs: { model: [wire] } });
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(1);
});

test("ports of different types cannot be wired", async ({ page }) => {
  const seen = writes(page);
  await open(page, plugins());
  // The engine's only input is host, so a session wire has nowhere to land.
  await dragPort(page, "nA/ag", "session", await centerOf(page, "nB/en", "host"));
  await page.waitForTimeout(200);
  expect(seen).toHaveLength(0);
});

test("deleting a wire removes it from the receiving node", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0));
  await open(page, plugins({ model: [wire] }));
  await page.locator(".react-flow__edge.wire-llm").click({ force: true });
  await page.keyboard.press("Delete");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ inputs: { model: [] } });
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(0);

  // A host wire says where the node lives and cannot be removed.
  await page.locator(".react-flow__edge.wire-host").first().click({ force: true });
  await page.keyboard.press("Delete");
  await page.waitForTimeout(200);
  expect(seen).toHaveLength(1);
});

test("dropping a wire on empty canvas offers the nodes that can take it, already wired", async ({ page }) => {
  const seen = writes(page);
  const both = plugins({}, [...builtins, engineType, agentType]);
  await page.route("**/api/v1/m/nB/nodes", (route) =>
    route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify(hosted("nB", "new", "test.agent", 600, 500, { model: [wire] })) }),
  );
  await open(page, both);
  // From a computer, every hosted type of that computer is offered.
  await dragFromHostHandle(page, "nB", emptySpot);
  await expect(page.getByRole("menuitem")).toHaveText(["Agent", "Engine", "Load"]);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);

  await dragPort(page, "nB/en", "llm", emptySpot);
  await expect(page.getByRole("menuitem")).toHaveText(["Agent"]);
  await page.getByRole("menuitem", { name: "Agent" }).click();
  await expect.poll(() => seen.length).toBe(1);
  const body = seen[0].postDataJSON();
  expect(body.type).toBe("test.agent");
  expect(body.inputs).toEqual({ host: [{ machine: "nB", node: "computer", port: "host" }], model: [wire] });
});

test("dropping a wire on a node's body wires its first matching input", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0, { model: [wire] }));
  await open(page, plugins());
  const body = await page.locator('[data-id="nA/ag"] header').boundingBox();
  if (!body) throw new Error("no agent header");
  await dragPort(page, "nB/en", "llm", { x: body.x + body.width / 2, y: body.y + body.height / 2 });
  await expect.poll(() => seen.length).toBe(1);
  expect(`${seen[0].method()} ${new URL(seen[0].url()).pathname}`).toBe("PATCH /api/v1/m/nA/nodes/ag");
  expect(seen[0].postDataJSON()).toEqual({ inputs: { model: [wire] } });
});

test("dragging a wire's end off onto empty canvas removes it", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0));
  await open(page, plugins({ model: [wire] }));
  const end = await page.locator(".react-flow__edge.wire-llm .react-flow__edgeupdater-target").boundingBox();
  if (!end) throw new Error("no wire end");
  await page.mouse.move(end.x + end.width / 2, end.y + end.height / 2);
  await page.mouse.down();
  await page.mouse.move(emptySpot.x, emptySpot.y, { steps: 12 });
  await page.mouse.up();
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ inputs: { model: [] } });
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(0);
  // A host wire has no draggable ends.
  await expect(page.locator(".react-flow__edge.wire-host .react-flow__edgeupdater")).toHaveCount(0);
});

test("dragging from an input to empty canvas adds a node with a matching output and wires it in", async ({ page }) => {
  const seen = writes(page);
  const created = hosted("nA", "e2", "test.engine", 300, 0);
  await page.route("**/api/v1/m/nA/nodes", (route) => route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify(created) }));
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0, { model: [{ machine: "nA", node: "e2", port: "llm" }] }));
  const events = plugins();
  // This computer can host an engine too, so the new node and its wire stay on it.
  (events[1] as { data: { types: unknown[] } }).data.types.push(engineType);
  await open(page, events);
  await dragPort(page, "nA/ag", "model", emptySpot);
  await expect(page.getByRole("menuitem")).toHaveText(["Engine"]);
  await page.getByRole("menuitem", { name: "Engine" }).click();
  await expect.poll(() => seen.length).toBe(2);
  expect(seen[0].postDataJSON()).toMatchObject({ type: "test.engine", inputs: { host: [{ machine: "nA", node: "computer", port: "host" }] } });
  expect(`${seen[1].method()} ${new URL(seen[1].url()).pathname}`).toBe("PATCH /api/v1/m/nA/nodes/ag");
  expect(seen[1].postDataJSON()).toEqual({ inputs: { model: [{ machine: "nA", node: "e2", port: "llm" }] } });
});

test("a node whose plugin is missing says so and keeps its place", async ({ page }) => {
  await open(page, plugins({}, builtins));
  const engine = page.locator('[data-id="nB/en"]');
  await expect(engine).toContainText("The plugin for this node is not installed");
  await expect(engine.locator(".react-flow__handle.source")).toHaveCount(0);
  await expect(page.locator(".react-flow__edge")).toHaveCount(2); // its host wire is still drawn
});

async function widgets(page: Page, fields: unknown[], values: Record<string, unknown> = {}) {
  const node = { ...hosted("nB", "en", "test.engine", 340, 260), fields: values };
  await page.route("**/api/v1/m/nB/nodes/en", async (route) => {
    Object.assign(node.fields, route.request().postDataJSON().fields);
    await route.fulfill({ json: node });
  });
  const events = plugins({}, [...builtins, { ...engineType, fields }]);
  (events[2].data as { nodes: unknown[] }).nodes[1] = node;
  await open(page, events);
  const element = page.locator('[data-id="nB/en"]');
  await expect(element).toBeVisible();
  return element;
}

test("node select loads, retains stored values, and retries errors", async ({ page }) => {
  let calls = 0;
  await page.route("**/api/v1/m/nB/nodes/en/call/models", async (route) => {
    calls++;
    await route.fulfill(calls === 2 ? { status: 500, json: {} } : { json: calls === 1 ? ["m1"] : [{ value: "m2", label: "Model two" }] });
  });
  const node = await widgets(page, [{ name: "model", widget: "select", options: { call: "models" } }], { model: "old" });
  const select = node.getByRole("combobox", { name: "model" });
  await expect(select.locator("option")).toHaveText(["", "old", "m1"]);
  await select.press("Space");
  await page.keyboard.press("Escape");
  await expect(select.locator("option:disabled")).toHaveText("Could not load options.");
  await select.press("Space");
  await page.keyboard.press("Escape");
  await expect(select.locator("option")).toHaveText(["", "old", "Model two"]);
  await select.selectOption("m2");
  await expect(select).toHaveValue("m2");
});

test("node select shows loading and waits for opening without a value", async ({ page }) => {
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  let calls = 0;
  await page.route("**/api/v1/m/nB/nodes/en/call/models", async (route) => {
    calls++;
    await pending;
    await route.fulfill({ json: ["m1"] });
  });
  const node = await widgets(page, [{ name: "model", widget: "select", options: { call: "models" } }]);
  const select = node.getByRole("combobox");
  expect(calls).toBe(0);
  await select.press("Space");
  await page.keyboard.press("Escape");
  await expect(select.locator("option:disabled")).toHaveText("Loading…");
  release();
  await expect(select.locator("option")).toHaveText(["", "m1"]);
});

test("path browser traps focus, navigates and commits one PATCH", async ({ page }) => {
  const paths: string[] = [];
  await page.route("**/api/v1/m/nB/nodes/en/call/browse", async (route) => {
    const path = route.request().postDataJSON().path;
    paths.push(path);
    await route.fulfill({ json: path === "/home/project" ? { path, parent: "/home", entries: [] } : { path: "/home", parent: "/", entries: [{ name: "project", dir: true }, { name: "file.txt", dir: false }] } });
  });
  const node = await widgets(page, [{ name: "folder", widget: "path" }], { folder: "/home" });
  const patches: Request[] = [];
  page.on("request", (r) => { if (r.method() === "PATCH") patches.push(r); });
  const browse = node.getByRole("button", { name: "Browse" });
  await browse.click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("button", { name: "project", exact: true })).toBeVisible();
  await expect(dialog.getByRole("button", { name: "file.txt" })).toHaveCount(0);
  await dialog.getByRole("button", { name: "Cancel" }).focus();
  await page.keyboard.press("Tab");
  expect(await dialog.evaluate((el) => el.contains(document.activeElement))).toBe(true);
  await dialog.getByRole("button", { name: "project", exact: true }).press("Enter");
  await expect(dialog.getByText("/home/project", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Use this folder" }).click();
  await expect(node.getByRole("textbox", { name: "folder" })).toHaveValue("/home/project");
  expect(patches.map((r) => r.postDataJSON())).toEqual([{ fields: { folder: "/home/project" } }]);
  expect([...new Set(paths)]).toEqual(["/home", "/home/project"]);
  await browse.click();
  await expect(dialog).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(browse).toBeFocused();
  expect(patches).toHaveLength(1);
});

test("rows and gauge follow status output without writes", async ({ page }) => {
  const node = await widgets(page, [{ name: "details", widget: "rows" }, { name: "progress", widget: "gauge" }]);
  const seen = writes(page);
  for (const progress of [0.25, 0.75]) {
    await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: { health: { type: "status", value: { rows: [{ label: "Model", value: "m1" }], progress } } }, status: { state: "ok" } } } });
    await expect(node).toContainText("Model");
    await expect(node).toContainText("m1");
    await expect(node.getByRole("meter", { name: "progress" })).toHaveAttribute("aria-valuenow", String(progress));
    await expect(node.locator(".meter-fill")).toHaveAttribute("style", `width: ${progress * 100}%;`);
  }
  expect(seen).toHaveLength(0);
});

test("error and starting nodes show logs and handle failures", async ({ page }) => {
  let calls = 0;
  await page.route("**/api/v1/m/nB/nodes/en/log", async (route) => {
    calls++;
    await route.fulfill(calls === 1 ? { status: 500, json: {} } : { json: { lines: ["First line", "Last line"] } });
  });
  await open(page, plugins());
  const node = page.locator('[data-id="nB/en"]');
  await node.getByRole("button", { name: "Show log" }).click();
  await expect(node).toContainText("Could not load log.");
  await node.getByRole("button", { name: "Hide log" }).click();
  await node.getByRole("button", { name: "Show log" }).click();
  await expect(node.locator("pre.nowheel")).toHaveText("First line\nLast line");
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: {}, status: { state: "starting" } } } });
  await expect(node.getByRole("button", { name: "Hide log" })).toBeVisible();
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: {}, status: { state: "ok" } } } });
  await expect(node.getByRole("button", { name: /log/ })).toHaveCount(0);
});

test("an open log keeps updating while the node starts", async ({ page }) => {
  let calls = 0;
  await page.route("**/api/v1/m/nB/nodes/en/log", async (route) => {
    calls++;
    await route.fulfill({ json: { lines: calls === 1 ? ["Loading model"] : ["Loading model", "Model ready"] } });
  });
  await open(page, plugins());
  const node = page.locator('[data-id="nB/en"]');
  await node.getByRole("button", { name: "Show log" }).click();
  await expect(node.locator("pre.nowheel")).toHaveText("Loading model");
  await expect(node.locator("pre.nowheel")).toHaveText("Loading model\nModel ready", { timeout: 5000 });
  await node.getByRole("button", { name: "Hide log" }).click();
  const closedAt = calls;
  await page.waitForTimeout(2500);
  expect(calls).toBe(closedAt);
});

test("secret fields do not echo saved values into the DOM", async ({ page }) => {
  const node = await widgets(page, [{ name: "token", widget: "text", secret: true }], { token: "old-secret" });
  const secret = node.locator('input[type="password"]');
  await expect(secret).toHaveValue("");
  expect(await node.innerHTML()).not.toContain("old-secret");
  await secret.fill("new-secret");
  await secret.press("Enter");
  await expect(secret).toHaveValue("");
  expect(await node.innerHTML()).not.toContain("new-secret");
  await secret.focus();
  await secret.press("Backspace");
  await expect(node).toBeVisible();
});

test("keyboard-only rename and add navigate menu choices", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nB/nodes/en", { ...hosted("nB", "en", "test.engine", 340, 260), title: "Renamed" });
  await page.route("**/api/v1/m/nB/nodes", (route) => route.fulfill({ json: hosted("nB", "new", "test.agent", 600, 500) }));
  await open(page, plugins({}, [...builtins, engineType, agentType]));
  const node = page.locator('[data-id="nB/en"]');
  await node.focus();
  await node.press("Enter");
  await expect(node).toHaveClass(/selected/);
  await node.press("F2");
  await page.getByRole("textbox", { name: "Name" }).fill("Renamed");
  await page.keyboard.press("Enter");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ title: "Renamed" });
  await page.locator('[data-id="nB/computer"] .react-flow__handle.source').focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("textbox", { name: "Filter" })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("menuitem").first()).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("menuitem", { name: "Engine" })).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("Enter");
  await expect.poll(() => seen.length).toBe(2);
  expect(seen[1].postDataJSON().inputs.host).toEqual([{ machine: "nB", node: "computer", port: "host" }]);
});

test("path browser handles Windows roots, parent navigation and malformed responses", async ({ page }) => {
  const paths: string[] = [];
  await page.route("**/api/v1/m/nB/nodes/en/call/browse", async (route) => {
    const path = route.request().postDataJSON().path;
    paths.push(path);
    await route.fulfill({ json: path === "C:\\" ? { path, parent: null, entries: [{ name: "work", dir: true }] } : path === "C:\\work" ? { path, parent: "C:\\", entries: [] } : { entries: null } });
  });
  const node = await widgets(page, [{ name: "folder", widget: "path" }], { folder: "C:\\" });
  await node.getByRole("button", { name: "Browse" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("button", { name: "Parent folder" })).toBeDisabled();
  await dialog.getByRole("button", { name: "work", exact: true }).press("Enter");
  await expect(dialog.getByText("C:\\work", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Parent folder" }).click();
  await expect(dialog.getByRole("button", { name: "work", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  const input = node.getByRole("textbox", { name: "folder" });
  await input.fill("invalid");
  await input.press("Enter");
  await expect(input).toHaveValue("invalid");
  await node.getByRole("button", { name: "Browse" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Could not browse folders.");
  await expect(dialog.getByRole("button", { name: "Use this folder" })).toBeDisabled();
  expect(paths).toContain("C:\\work");
});

test("display widgets handle malformed or missing offers and clamp gauges", async ({ page }) => {
  const node = await widgets(page, [{ name: "details", widget: "rows" }, { name: "progress", widget: "gauge" }]);
  for (const [value, fraction] of [[2, "1"], [-1, "0"], [null, null], ["invalid", null]] as const) {
    await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: { status: { type: "status", value } }, status: { state: "ok" } } } });
    if (fraction === null) await expect(node.getByRole("meter")).not.toHaveAttribute("aria-valuenow");
    else await expect(node.getByRole("meter")).toHaveAttribute("aria-valuenow", fraction);
  }
  await emit(page, { type: "state", machine: "nB", data: { id: "en", state: { outputs: { status: { type: "status", value: { rows: [null, { label: "bad", value: {} }, { label: "Count", value: 2 }] } } }, status: { state: "ok" } } } });
  await expect(node.locator("dt")).toHaveText(["Count"]);
  await emit(page, { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] });
  await expect(node.locator("dt")).toHaveCount(0);
  await expect(node.getByRole("meter")).toHaveAttribute("aria-valuetext", "Not available");
});


test("hosted nodes sharing a computer name show DNS", async ({ page }) => {
 await open(page, [
  { type: "machines", data: [machine("nA", {self: true, name: "same"}), machine("nB", {name: "same"})] },
  { type: "snapshot", machine: "nA", data: {nodes: [computer(0)]} },
  { type: "snapshot", machine: "nB", data: {nodes: [computer(220), load("nB", 220), hosted("nB", "en", "missing.engine", 700, 220)]} },
 ]);
 await expect(page.locator('[data-id="nB/aaaa"]')).toContainText("nB.example.ts.net");
 await expect(page.locator('[data-id="nB/en"]')).toContainText("nB.example.ts.net");
});


test("an expired token explains how to reopen the canvas", async ({ page }) => {
 await page.route("**/api/v1/machines", route => route.fulfill({status: 401}));
 await open(page, twoMachines);
 await expect(page.getByTestId("node-computer")).toHaveCount(2);
 await page.evaluate(() => (window as unknown as {__drop: () => void}).__drop());
 await expect(page.getByRole("status")).toContainText("agenttree open");
});


test("a mismatched remote offer shows the engine's wire type error", async ({ page }) => {
 await open(page, plugins({model: [wire]}, [...builtins, {...engineType, outputs: [{name: "llm", type: "status"}]}]));
 await expect(page.locator('[data-id="nA/ag"]')).toBeVisible();
 await emit(page, {type: "state", machine: "nA", data: {id: "ag", state: {outputs: {}, status: {
  state: "error", message: 'Input "model" takes llm wires, but it is wired to a status port.'
 }}}});
 await expect(page.locator('[data-id="nA/ag"]').getByTestId("node-status")).toContainText("takes llm wires");
});


test("moving an engine rewires its dependent before deleting the source", async ({ page }) => {
 const seen = writes(page);
 await page.route("**/api/v1/m/nA/nodes", route => route.fulfill({status: 201, json: hosted("nA", "new", "test.engine", 340, 260)}));
 await page.route("**/api/v1/m/nA/nodes/ag", route => route.fulfill({json: hosted("nA", "ag", "test.agent", 700, 0, {model: [{...wire, machine: "nA", node: "new"}]})}));
 await page.route("**/api/v1/m/nB/nodes/en", route => route.fulfill({status: 204}));
 await open(page, plugins({model: [wire]}));
 await dragHostTo(page, "nA", "nB/en");
 await expect.poll(() => seen.length).toBe(3);
 expect(seen.map(r => r.method())).toEqual(["POST", "PATCH", "DELETE"]);
 expect(seen[1].postDataJSON()).toEqual({inputs: {model: [{...wire, machine: "nA", node: "new"}]}});
});


test("saved secrets are indicated without putting them in the input", async ({ page }) => {
 const events = plugins();
 const data = events[2].data as {nodes: unknown[]; types: unknown[]};
 data.nodes = [computer(260), {...hosted("nB", "en", "test.engine", 340, 260), fields: {key: ""}, secretSet: ["key"]}];
 data.types = [...builtins, {...engineType, fields: [{name: "key", widget: "text", secret: true}]}];
 await open(page, events);
 const input = page.getByRole("textbox", {name: "key"});
 await expect(input).toHaveValue("");
 await expect(input).toHaveAttribute("placeholder", "Saved");
 await expect(input).toHaveAttribute("type", "password");
 const seen = writes(page);
 await dragHostTo(page, "nA", "nB/en");
 await expect(page.getByTestId("error-bar")).toContainText("saved secrets");
 expect(seen).toHaveLength(0);
});


test("host controls appear once the daemon answers after a failed first request", async ({ page }) => {
 let reads = 0;
 let answering = false;
 await page.route("**/api/v1/local/info", route => { reads++; return answering ? route.fulfill({json: {loopback: true}}) : route.abort(); });
 await open(page, twoMachines);
 await expect.poll(() => reads).toBeGreaterThan(0);
 await expect(page.getByRole("button", {name: "Connection", exact: true})).toHaveCount(0);
 answering = true;
 await page.evaluate(() => (window as unknown as {__drop: () => void}).__drop());
 await page.evaluate(() => (window as unknown as {__reopen: () => void}).__reopen());
 await expect(page.getByRole("button", {name: "Connection", exact: true})).toBeVisible();
});

test("store load warnings are shown once", async ({ page }) => {
 let reads = 0;
 await page.route("**/api/v1/local/info", route => { reads++; return route.fulfill({json: {warnings: ["nodes.json was unreadable; kept nodes.corrupt-1.json"]}}); });
 await open(page, twoMachines);
 await expect(page.getByTestId("error-bar")).toContainText("nodes.corrupt-1.json");
 await page.getByRole("button", {name: "Dismiss"}).click();
 const initialReads = reads;
 await emit(page, twoMachines[0]);
 await expect(page.getByTestId("error-bar")).toHaveCount(0);
 expect(reads).toBe(initialReads);
});


test("Tailscale availability has a recoverable banner", async ({ page }) => {
 await open(page, twoMachines);
 await expect(page.getByTestId("node-computer")).toHaveCount(2);
 await emit(page, {type: "tailnet", machine: "nA", data: {available: false, reason: "signed out"}});
 await expect(page.getByTestId("tailnet-bar")).toContainText("signed out");
 await emit(page, {type: "tailnet", machine: "nA", data: {available: true, reason: ""}});
 await expect(page.getByTestId("tailnet-bar")).toHaveCount(0);
 // A known cause gets a plain instruction instead of Tailscale's own words.
 await emit(page, {type: "tailnet", machine: "nA", data: {available: false, reason: "tailscale unavailable: backend state \"Stopped\"", cause: "stopped"}});
 await expect(page.getByTestId("tailnet-bar")).toHaveText("Tailscale is turned off, so your other computers are not shown. Open Tailscale and connect.");
});


test("a saved secret can be cleared without exposing it", async ({ page }) => {
 const events = plugins();
 const data = events[2].data as {nodes: unknown[]; types: unknown[]};
 data.nodes = [computer(260), {...hosted("nB", "en", "test.engine", 340, 260), fields: {key: ""}, secretSet: ["key"]}];
 data.types = [...builtins, {...engineType, fields: [{name: "key", widget: "text", secret: true}]}];
 const seen = writes(page);
 await echoPatch(page, "**/api/v1/m/nB/nodes/en", {...hosted("nB", "en", "test.engine", 340, 260), fields: {key: ""}, secretSet: []});
 await open(page, events);
 await page.getByRole("button", {name: "Clear saved value"}).click();
 await expect.poll(() => seen.length).toBe(1);
 expect(seen[0].postDataJSON()).toEqual({fields: {key: ""}});
 await expect(page.getByRole("textbox", {name: "key"})).toHaveValue("");
});


test("a failed move restores dependent wires before removing the copy", async ({ page }) => {
 const seen = writes(page);
 await page.route("**/api/v1/m/nA/nodes", route => route.fulfill({status: 201, json: hosted("nA", "new", "test.engine", 340, 260)}));
 await page.route("**/api/v1/m/nA/nodes/ag", route => route.fulfill({json: hosted("nA", "ag", "test.agent", 700, 0)}));
 await page.route("**/api/v1/m/nB/nodes/en", route => route.fulfill({status: 500, json: {error: {message: "Could not delete original"}}}));
 await page.route("**/api/v1/m/nA/nodes/new", route => route.fulfill({status: 204}));
 await open(page, plugins({model: [wire]}));
 await dragHostTo(page, "nA", "nB/en");
 await expect.poll(() => seen.length).toBe(5);
 expect(seen.map(r => r.method())).toEqual(["POST", "PATCH", "DELETE", "PATCH", "DELETE"]);
 expect(seen[3].postDataJSON()).toEqual({inputs: {model: [wire]}});
 await expect(page.getByTestId("error-bar")).toContainText("Could not delete original");
});

test("a move skips and warns about dependents on offline computers", async ({ page }) => {
 const seen = writes(page);
 const events = plugins();
 events[0] = {type: "machines", data: [machine("nA", {self: true}), machine("nB"), machine("nC", {state: "offline"})]} as typeof events[0];
 events.push({type: "snapshot", machine: "nC", data: {nodes: [computer(500), hosted("nC", "ag", "test.agent", 700, 0, {model: [wire]})], types: [...builtins, agentType], states: {}}});
 await page.route("**/api/v1/m/nA/nodes", route => route.fulfill({status: 201, json: hosted("nA", "new", "test.engine", 340, 260)}));
 await page.route("**/api/v1/m/nB/nodes/en", route => route.fulfill({status: 204}));
 await open(page, events);
 await dragHostTo(page, "nA", "nB/en");
 await expect(page.getByTestId("error-bar")).toContainText("offline computers were skipped");
 expect(seen.map(r => r.method())).toEqual(["POST", "DELETE"]);
});


test("reconnection takes precedence over the Tailscale notice", async ({ page }) => {
 await open(page, twoMachines);
 await expect(page.getByTestId("node-computer")).toHaveCount(2);
 await emit(page, {type: "tailnet", machine: "nA", data: {available: false, reason: "signed out"}});
 await expect(page.getByTestId("tailnet-bar")).toBeVisible();
 await page.evaluate(() => (window as unknown as {__drop: () => void}).__drop());
 await expect(page.getByTestId("tailnet-bar")).toHaveCount(0);
 await expect(page.getByRole("status")).toContainText("Reconnecting");
});


for (const [widget, draft, value] of [["number", "12", 12], ["toggle", "true", true]] as const) {
 test(`secret ${widget} fields preserve their value type and clear the draft`, async ({page}) => {
  const events = plugins();
  const data = events[2].data as {types: unknown[]};
  data.types = [...builtins, {...engineType, fields: [{name: "key", widget, secret: true}]}];
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nB/nodes/en", {...hosted("nB", "en", "test.engine", 340, 260), fields: {key: ""}, secretSet: ["key"]});
  await open(page, events);
  const input = page.getByRole("textbox", {name: "key"});
  await input.fill(draft);
  await input.press("Enter");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({fields: {key: value}});
  await expect(input).toHaveValue("");
 });
}

test("clicking a source handle opens the add menu, and Quick AI Agent wires workspace, engine, agent, and terminal", async ({ page }) => {
  const quickAgentType = {
    name: "claude-code.agent",
    title: "Claude Code",
    face: "agent",
    inputs: [{ name: "host", type: "host" }, { name: "workspace", type: "workspace" }, { name: "llm", type: "llm", many: true }],
    outputs: [{ name: "session", type: "session" }],
    fields: [],
  };
  const llmEngineType = {
    name: "test.llm",
    title: "Test LLM",
    inputs: [{ name: "host", type: "host" }],
    outputs: [{ name: "llm", type: "llm" }],
    fields: [
      { name: "enabled", widget: "toggle", label: "Enabled", default: false },
      { name: "model", widget: "select", label: "Model", options: ["", "llama3"] },
    ],
  };
  const engineNode = { ...hosted("nA", "en", "test.llm", 0, 260), fields: { enabled: false, model: "llama3" } };
  const events = [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0), engineNode], types: [...builtins, llmEngineType, quickAgentType], states: {} } },
  ];
  const created: Record<string, unknown>[] = [];
  let seq = 0;
  await page.route("**/api/v1/m/nA/nodes", async (route) => {
    const body = route.request().postDataJSON() as Record<string, unknown>;
    created.push(body);
    seq += 1;
    await route.fulfill({ status: 201, json: { id: `auto-${seq}`, fields: {}, ...body } });
  });
  let patchedFields: unknown;
  await page.route("**/api/v1/m/nA/nodes/en", async (route) => {
    patchedFields = route.request().postDataJSON();
    await route.fulfill({ json: { ...engineNode, fields: { enabled: true, model: "llama3" } } });
  });

  await open(page, events);
  await page.locator('[data-id="nA/computer"] .react-flow__handle.source').click();
  await expect(page.getByRole("menu")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);

  await page.getByRole("button", { name: "Enable & load model", exact: true }).click();
  await expect.poll(() => patchedFields).toEqual({ fields: { enabled: true } });

  await page.getByRole("button", { name: "Quick AI Agent", exact: true }).click();
  await expect.poll(() => created.length).toBe(3);
  expect(created[0].type).toBe("workspace");
  expect(created[1]).toMatchObject({
    type: "claude-code.agent",
    inputs: {
      host: [{ machine: "nA", node: "computer", port: "host" }],
      workspace: [{ machine: "nA", node: "auto-1", port: "workspace" }],
      llm: [{ machine: "nA", node: "en", port: "llm" }],
    },
  });
  expect(created[2]).toMatchObject({
    type: "terminal",
    inputs: { session: [{ machine: "nA", node: "auto-2", port: "session" }] },
  });
});

test("agent Open terminal creates a terminal node and starts an unstarted agent", async ({ page }) => {
  const quickAgentType = {
    name: "claude-code.agent",
    title: "Claude Code",
    face: "agent",
    inputs: [{ name: "host", type: "host" }],
    outputs: [{ name: "session", type: "session" }],
    fields: [],
  };
  const agentNode = { id: "ag", type: "claude-code.agent", title: "Claude Code", position: { x: 340, y: 0 }, fields: {}, inputs: { host: [{ machine: "nA", node: "computer", port: "host" }] } };
  const events = [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0), agentNode], types: [...builtins, quickAgentType], states: { ag: { outputs: {}, status: { state: "ok", message: "Not started" } } } } },
  ];
  let createdTerminal: unknown;
  let started = false;
  await page.route("**/api/v1/m/nA/nodes", async (route) => {
    createdTerminal = route.request().postDataJSON();
    await route.fulfill({ status: 201, json: { id: "term-1", fields: {}, ...(createdTerminal as object) } });
  });
  await page.route("**/api/v1/m/nA/nodes/ag/call/start", async (route) => {
    started = true;
    await route.fulfill({ json: null });
  });

  await open(page, events);
  await page.getByRole("button", { name: "Open terminal", exact: true }).click();
  await expect.poll(() => createdTerminal).toMatchObject({
    type: "terminal",
    inputs: { session: [{ machine: "nA", node: "ag", port: "session" }] },
  });
  await expect.poll(() => started).toBe(true);
});

test("access folder browser and Connection dialog configure folders and Cloudflare settings", async ({ page }) => {
  let savedAccess: unknown;
  let savedCloudflare: unknown;
  await page.route("**/api/v1/m/*/access/settings", (route) => route.fulfill({ json: { allowAccess: "folders", folders: [], allowRemotePluginInstall: false } }));
  await page.route("**/api/v1/local/access/settings", async (route) => {
    savedAccess = route.request().postDataJSON();
    await route.fulfill({ json: savedAccess });
  });
  await page.route("**/api/v1/local/browse", async (route) => {
    const req = route.request().postDataJSON() as { path: string };
    await route.fulfill({
      json: req.path === "/work"
        ? { path: "/work", parent: "/", entries: [] }
        : { path: "/", parent: null, entries: [{ name: "work", dir: true }] },
    });
  });
  await page.route("**/api/v1/local/cloudflare", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: {
          machine: "m-local-123",
          name: "alpha",
          configured: true,
          secretSet: true,
          config: {
            teamDomain: "team.cloudflareaccess.com",
            audience: "aud1",
            hostname: "a.example.com",
            clientId: "cid1",
            clientSecret: "",
            withoutTailscale: false,
            peers: [],
          },
        },
      });
      return;
    }
    savedCloudflare = route.request().postDataJSON();
    await route.fulfill({
      json: {
        machine: "m-local-123",
        name: "alpha",
        configured: true,
        secretSet: true,
        config: (savedCloudflare as { config: unknown }).config,
      },
    });
  });

  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "beta" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
    { type: "snapshot", machine: "nB", data: { nodes: [computer(500), load("nB", 500)] } },
  ]);
  await openSharing(page.locator('[data-id="nA/computer"]'));
  await page.getByRole("button", { name: "Browse & add folder…", exact: true }).click();
  const folderDialog = page.getByRole("dialog");
  await folderDialog.getByRole("button", { name: "work", exact: true }).click();
  await folderDialog.getByRole("button", { name: "Use this folder", exact: true }).click();
  await expect.poll(() => savedAccess).toEqual({ allowAccess: "folders", folders: ["/work"], allowRemotePluginInstall: false });

  await page.getByRole("button", { name: "Connection", exact: true }).click();
  const connDialog = page.getByRole("dialog");
  await expect(connDialog.getByLabel("This computer's Machine ID")).toHaveValue("m-local-123");
  await connDialog.getByLabel("Use Cloudflare only (without Tailscale)").check();
  await connDialog.getByRole("button", { name: "Add computer", exact: true }).click();
  await connDialog.getByLabel("Machine ID", { exact: true }).fill("m-peer-456");
  await connDialog.getByLabel("Display name", { exact: true }).fill("beta");
  await connDialog.getByLabel("Public hostname", { exact: true }).fill("b.example.com");
  await connDialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect.poll(() => savedCloudflare).toEqual({
    enabled: true,
    config: {
      teamDomain: "team.cloudflareaccess.com",
      audience: "aud1",
      hostname: "a.example.com",
      clientId: "cid1",
      clientSecret: "",
      withoutTailscale: true,
      peers: [{ machine: "m-peer-456", name: "beta", hostname: "b.example.com", clientId: "" }],
    },
  });
  await expect(connDialog).toContainText("Restart AgentTree");
});

test("Connection dialog does not delete an unreadable Cloudflare config on Save", async ({ page }) => {
  let saves = 0;
  await page.route("**/api/v1/local/cloudflare", async (route) => {
    if (route.request().method() !== "GET") saves++;
    await route.fulfill({
      json: { machine: "m-local-123", name: "alpha", configured: false, secretSet: false, error: "cloudflare.json holds a secret but other users can read it; run chmod 600 on it" },
    });
  });
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
  ]);
  await page.getByRole("button", { name: "Connection", exact: true }).click();
  const connDialog = page.getByRole("dialog");
  await expect(connDialog.getByRole("alert")).toContainText("chmod 600");
  // Saving now would send enabled=false, which removes the file the person is trying to repair.
  await expect(connDialog.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
  await connDialog.getByLabel("Enable Cloudflare connection").check();
  await expect(connDialog.getByRole("button", { name: "Save", exact: true })).toBeEnabled();
  expect(saves).toBe(0);
});

test("right-clicking empty canvas offers node types per online computer and adds one where clicked", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes", (route) =>
    route.fulfill({ status: 201, contentType: "application/json", body: JSON.stringify({ ...load("nB", 400), id: "bbbb" }) }),
  );
  await open(page, twoMachines);
  // The hint lives behind the help button once the canvas holds more than computers.
  await expect(page.getByText(/^Right-click the canvas to add a node\./)).toHaveCount(0);
  await page.getByRole("button", { name: "How to use the canvas", exact: true }).click();
  await expect(page.getByText(/^Right-click the canvas to add a node\./)).toBeVisible();
  await page.mouse.click(emptySpot.x, emptySpot.y, { button: "right" });
  const menu = page.getByRole("menu", { name: "Add a node" });
  await expect(menu.getByRole("group", { name: "alpha (This computer)" })).toBeVisible();
  await menu.getByRole("group", { name: "beta" }).getByRole("menuitem", { name: "Load" }).click();
  await expect.poll(() => seen.length).toBe(1);
  expect(new URL(seen[0].url()).pathname).toBe("/api/v1/m/nB/nodes");
  const body = seen[0].postDataJSON();
  expect(body.type).toBe("load");
  expect(body.inputs.host).toEqual([{ machine: "nB", node: "computer", port: "host" }]);
  await expect(page.getByRole("menu")).toHaveCount(0);
  await expect(page.locator('[data-id="nB/bbbb"]')).toBeVisible();
});

test("a deleted node leaves the canvas even when its delete event never arrives", async ({ page }) => {
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) => route.fulfill({ status: 204 }));
  await open(page, twoMachines);
  await page.locator('[data-id="nB/aaaa"]').click();
  await page.keyboard.press("Delete");
  // An unrelated update re-renders the canvas from the server's view; the node must stay gone.
  await emit(page, { type: "node", machine: "nA", data: { node: { ...computer(0), title: "Renamed" } } });
  await expect(page.locator('[data-id="nB/aaaa"]')).toHaveCount(0);
});

test("right-click delete removes a node that its owner already deleted", async ({ page }) => {
  await page.route("**/api/v1/m/nB/nodes/aaaa", (route) =>
    route.fulfill({ status: 404, contentType: "application/json", body: JSON.stringify({ error: { code: "not_found", message: "The node does not exist." } }) }),
  );
  await open(page, twoMachines);
  await page.locator('[data-id="nB/aaaa"]').click({ button: "right" });
  await page.getByRole("menuitem", { name: "Delete node" }).click();
  await expect(page.locator('[data-id="nB/aaaa"]')).toHaveCount(0);
  await expect(page.getByTestId("error-bar")).toHaveCount(0);
});

test("right-clicking a computer offers to add a node but never to delete it", async ({ page }) => {
  await open(page, twoMachines);
  await page.locator('[data-id="nB/computer"] .node-title, [data-id="nB/computer"]').first().click({ button: "right", position: { x: 10, y: 10 } });
  await expect(page.getByRole("menuitem", { name: "Delete node" })).toHaveCount(0);
  await page.getByRole("menuitem", { name: "Add node" }).click();
  await expect(page.getByRole("menu", { name: "Add to this computer" }).getByRole("menuitem", { name: "Load" })).toBeVisible();
});

test("a model list that cannot be read shows why and lets the value be typed", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nB/nodes/en/call/models", (route) =>
    route.fulfill({ status: 400, json: { error: { code: "invalid", message: 'Cannot find the program "lms". Enter its full path in the "lms program" field.' } } }),
  );
  const node = await widgets(page, [
    { name: "cli", widget: "text", label: "lms program", default: "lms", local: true, help: "Enter the full path to lms." },
    { name: "model", widget: "select", options: { call: "models" } },
  ]);
  await node.getByText("How to set this").click();
  await expect(node.getByText("Enter the full path to lms.")).toBeVisible();

  const select = node.getByRole("combobox", { name: "model" });
  await select.press("Space");
  await page.keyboard.press("Escape");
  await expect(node.getByRole("alert")).toContainText('Cannot find the program "lms"');
  await node.getByRole("button", { name: "Type it instead" }).click();
  const box = node.getByRole("textbox", { name: "model" });
  await box.fill("qwen3-8b");
  await box.press("Enter");
  const patches = () => seen.filter((r) => r.method() === "PATCH");
  await expect.poll(() => patches().length).toBe(1);
  expect(patches()[0].postDataJSON()).toEqual({ fields: { model: "qwen3-8b" } });
  await node.getByRole("button", { name: "Choose from list" }).click();
  await expect(node.getByRole("combobox", { name: "model" })).toHaveValue("qwen3-8b");
});

test("deleting a node with wires offers only the node's undo", async ({ page }) => {
  await page.route("**/api/v1/m/nB/nodes/en", (route) => route.fulfill({ status: 204 }));
  await page.route("**/api/v1/m/nA/nodes/ag", (route) => route.fulfill({ json: hosted("nA", "ag", "test.agent", 700, 0, route.request().postDataJSON().inputs) }));
  await open(page, plugins({ model: [wire] }));
  const texts: string[] = [];
  await page.exposeFunction("recordUndo", (t: string) => { texts.push(t); });
  await page.evaluate(() => new MutationObserver(() => {
    const bar = document.querySelector("[data-testid=undo-bar]");
    if (bar) (window as unknown as { recordUndo: (t: string) => void }).recordUndo(bar.textContent ?? "");
  }).observe(document.body, { childList: true, subtree: true, characterData: true }));
  await page.locator('[data-id="nB/en"] header').click();
  await page.keyboard.press("Delete");
  await expect(page.getByTestId("undo-bar")).toContainText("Node deleted.");
  expect(texts.filter((t) => t.includes("Wire removed"))).toEqual([]);
});

test("a removed wire comes back with Undo", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nA/nodes/ag", (route) => route.fulfill({ json: hosted("nA", "ag", "test.agent", 700, 0, route.request().postDataJSON().inputs) }));
  await open(page, plugins({ model: [wire] }));
  await page.locator(".react-flow__edge.wire-llm").click({ button: "right", force: true });
  await page.getByRole("menuitem", { name: "Delete wire" }).click();
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(0);
  const bar = page.getByTestId("undo-bar");
  await expect(bar).toHaveText(/Wire removed\./);
  await bar.getByRole("button", { name: "Undo", exact: true }).click();
  await expect.poll(() => seen.length).toBe(2);
  expect(seen.map((r) => r.postDataJSON())).toEqual([{ inputs: { model: [] } }, { inputs: { model: [wire] } }]);
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(1);
  await expect(bar).toHaveCount(0);
});

test("undoing a wire removal replaces what took its place on a single input", async ({ page }) => {
  const seen = writes(page);
  await page.route("**/api/v1/m/nA/nodes/ag", (route) => route.fulfill({ json: hosted("nA", "ag", "test.agent", 700, 0, route.request().postDataJSON().inputs) }));
  await open(page, plugins({ model: [wire] }));
  await page.locator(".react-flow__edge.wire-llm").click({ button: "right", force: true });
  await page.getByRole("menuitem", { name: "Delete wire" }).click();
  const bar = page.getByTestId("undo-bar");
  await expect(bar).toHaveText(/Wire removed\./);
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(0);
  // Meanwhile a wire from another engine fills the agent's one model input.
  const other = { machine: "nB", node: "en2", port: "llm" };
  await emit(page, { type: "node", machine: "nB", data: { node: hosted("nB", "en2", "test.engine", 340, 520) } });
  await emit(page, { type: "node", machine: "nA", data: { node: hosted("nA", "ag", "test.agent", 700, 0, { model: [other] }) } });
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(1);
  await bar.getByRole("button", { name: "Undo", exact: true }).click();
  await expect.poll(() => seen.length).toBe(2);
  expect(seen[1].postDataJSON()).toEqual({ inputs: { model: [wire] } });
});

test("right-clicking a wire deletes it, and a host wire explains why it stays", async ({ page }) => {
  const seen = writes(page);
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0));
  await open(page, plugins({ model: [wire] }));
  await page.locator(".react-flow__edge.wire-llm").click({ button: "right", force: true });
  await page.getByRole("menuitem", { name: "Delete wire" }).click();
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ inputs: { model: [] } });
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(0);

  await page.locator(".react-flow__edge.wire-host").first().click({ button: "right", force: true });
  const menu = page.getByRole("menu", { name: "Wire" });
  await expect(menu).toContainText("which computer runs the node");
  await expect(menu.getByRole("menuitem", { name: "Delete wire" })).toHaveCount(0);
  await expect(menu.getByRole("menuitem", { name: "Delete node" })).toBeVisible();
});

test("deleting two wires of one port removes both", async ({ page }) => {
  const seen = writes(page);
  const second = { machine: "nA", node: "en2", port: "llm" };
  await echoPatch(page, "**/api/v1/m/nA/nodes/ag", hosted("nA", "ag", "test.agent", 700, 0));
  const events = plugins({ model: [wire, second] });
  (events[1].data as { nodes: unknown[] }).nodes.push({ ...hosted("nA", "en2", "test.engine", 340, 0) });
  (events[1].data as { types: unknown[] }).types.push(engineType);
  await open(page, events);
  await expect(page.locator(".react-flow__edge.wire-llm")).toHaveCount(2);
  await page.locator(".react-flow__edge.wire-llm").nth(0).click({ force: true });
  await page.locator(".react-flow__edge.wire-llm").nth(1).click({ force: true, modifiers: ["ControlOrMeta"] });
  await page.keyboard.press("Delete");
  await expect.poll(() => seen.length).toBe(1);
  expect(seen[0].postDataJSON()).toEqual({ inputs: { model: [] } });
});

test("the canvas hint opens by itself while only computers are on the canvas, and folds behind its button", async ({ page }) => {
  await open(page, [
    { type: "machines", data: [machine("nA", { self: true, name: "alpha" })] },
    { type: "snapshot", machine: "nA", data: { nodes: [computer(0)] } },
  ]);
  const hint = page.getByText(/^Right-click the canvas to add a node\./);
  const help = page.getByRole("button", { name: "How to use the canvas", exact: true });
  await expect(hint).toBeVisible();
  await expect(help).toHaveAttribute("aria-expanded", "true");
  await help.click();
  await expect(hint).toHaveCount(0);
  await expect(help).toHaveAttribute("aria-expanded", "false");
});

test("computer permissions stay folded until Sharing & access is opened", async ({ page }) => {
  await page.route("**/api/v1/m/*/access/settings", (route) => route.fulfill({ json: { allowAccess: "on", folders: [], allowRemotePluginInstall: false } }));
  await open(page, twoMachines);
  const local = page.locator('[data-id="nA/computer"]');
  const plugins = local.getByRole("checkbox", { name: "Allow remote plugin install", exact: true });
  await expect(plugins).toBeHidden();
  await openSharing(local);
  await expect(plugins).toBeVisible();
  await expect(local.getByRole("combobox", { name: "Allow access", exact: true })).toBeVisible();
});
