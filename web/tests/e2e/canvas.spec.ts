import { expect, test, type Page, type Request } from "@playwright/test";

interface Machine {
  id: string;
  name: string;
  dnsName: string;
  os: string;
  state: string;
  self: boolean;
  version: string;
  protocol: number;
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
  const handle = page.locator(`[data-id="${machineId}/computer"] .react-flow__handle.source`);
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
    await dragFromHostHandle(page, "nB", emptySpot);
    await expect(page.getByRole("menuitem", { name: "負載" })).toBeVisible();
  });
});
