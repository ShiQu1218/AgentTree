import { test, expect, type Page } from "@playwright/test";

// These tests use this computer's own canvas, which the daemon reports as the loopback viewer;
// a test that serves its own answer registers it later, and later routes take precedence.
test.beforeEach(async ({ page }) => {
  await page.route("**/api/v1/local/info", (route) => route.fulfill({ json: { loopback: true } }));
});

async function openComputer(page: Page) {
  await page.addInitScript(() => {
    Object.assign(window, { EventSource: class {
      listeners: Record<string, ((e: { data: string }) => void)[]> = {};
      onopen: (() => void) | null = null;
      constructor() {
        setTimeout(() => {
          this.onopen?.();
          const emit = (type: string, event: unknown) => this.listeners[type]?.forEach((fn) => fn({ data: JSON.stringify(event) }));
          emit("machines", { type: "machines", data: [{ id: "self", name: "Computer", os: "windows", state: "online", self: true, protocol: 2 }] });
          emit("snapshot", { type: "snapshot", machine: "self", data: {
            nodes: [{ id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } }],
            states: { computer: { status: { state: "ok" } } },
          } });
        }, 0);
      }
      addEventListener(type: string, fn: (e: { data: string }) => void) { (this.listeners[type] ??= []).push(fn); }
      close() {}
    } });
  });
  await page.route("**/api/v1/local/screen/settings", (route) => route.fulfill({ json: { allowScreenView: true, allowScreenControl: true, allowClipboard: true } }));
  await page.route("**/api/v1/m/self/access/settings", (route) => route.fulfill({ json: { allowAccess: "off", folders: [], allowRemotePluginInstall: false } }));
}

test("administrator mode asks the host and shows when it runs elevated", async ({ page }) => {
  await openComputer(page);
  let status = { supported: true, enabled: false, running: false };
  const posts: unknown[] = [];
  await page.route("**/api/v1/local/elevation", async (route) => {
    if (route.request().method() === "POST") {
      posts.push(route.request().postDataJSON());
      await route.fulfill({ status: 202, json: status });
      // The host approved the prompt and the daemon came back elevated.
      status = { supported: true, enabled: true, running: true };
      return;
    }
    await route.fulfill({ json: status });
  });
  await page.goto("/");
  await page.getByText("Sharing & access", { exact: true }).click();
  await expect(page.getByText("Running without administrator rights.")).toBeVisible();
  await page.getByRole("checkbox", { name: "Administrator mode" }).check();
  await expect(page.getByRole("status")).toContainText("Approve the administrator prompt");
  expect(posts).toEqual([{ enabled: true }]);
  await expect(page.getByText("Running with administrator rights.")).toBeVisible();
  await expect(page.getByRole("checkbox", { name: "Administrator mode" })).toBeChecked();
  await expect(page.getByRole("status")).toHaveCount(0);
});

test("administrator mode is hidden where it is unsupported", async ({ page }) => {
  await openComputer(page);
  await page.route("**/api/v1/local/elevation", (route) => route.fulfill({ json: { supported: false, enabled: false, running: false } }));
  await page.goto("/");
  await page.getByText("Sharing & access", { exact: true }).click();
  await expect(page.getByRole("checkbox", { name: "Allow remote control" })).toBeVisible();
  await expect(page.getByRole("checkbox", { name: "Administrator mode" })).toHaveCount(0);
});
