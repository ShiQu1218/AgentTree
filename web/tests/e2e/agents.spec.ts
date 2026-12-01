import { test, expect, type Page } from "@playwright/test";

const machine = { id: "nA", name: "alpha", dnsName: "alpha.ts.net", os: "windows", state: "online", self: true, version: "test", protocol: 2 };
const agentType = { name: "claude-code.agent", title: "Claude Code", face: "agent", inputs: [{ name: "host", type: "host" }, { name: "llm", type: "llm", many: true }], outputs: [{ name: "session", type: "session" }], fields: [{ name: "model", widget: "select", label: "Model", default: "default", options: { call: "models" } }] };
const agent = { id: "agent", type: agentType.name, title: "Claude Code", position: { x: 0, y: 0 }, fields: { model: "default" }, inputs: {} };

async function open(page: Page, nodes: unknown[], types: unknown[]) {
  const events = [
    { type: "machines", data: [machine] },
    { type: "snapshot", machine: "nA", data: { nodes, types, states: { agent: { outputs: { session: { type: "session", value: { machine: "nA", sessionId: "agent" } } }, status: { state: "ok", message: "Not started" } } } } },
  ];
  await page.addInitScript((initial) => {
    type Listener = (event: { data: string }) => void;
    class Source {
      onopen: (() => void) | null = null;
      listeners: Record<string, Listener[]> = {};
      constructor() { setTimeout(() => { this.onopen?.(); initial.forEach((event) => this.emit(event)); }, 0); (window as unknown as { emit: (event: unknown) => void }).emit = (event) => this.emit(event as { type: string }); }
      addEventListener(type: string, listener: Listener) { (this.listeners[type] ??= []).push(listener); }
      emit(event: { type: string }) { this.listeners[event.type]?.forEach((listener) => listener({ data: JSON.stringify(event) })); }
      close() {}
    }
    window.EventSource = Source as unknown as typeof EventSource;
  }, events);
  await page.goto("/");
}

test("agent buttons call actions, model edit keeps the session, and pending changes are shown", async ({ page }) => {
  const actions: string[] = [];
  await page.route("**/nodes/agent/call/*", async (route) => {
    const action = route.request().url().split("/").at(-1)!;
    actions.push(action);
    await route.fulfill({ json: action === "models" ? ["default", "remote-model"] : null });
  });
  let fields: unknown;
  await page.route("**/nodes/agent", async (route) => { fields = route.request().postDataJSON().fields; await route.fulfill({ json: { ...agent, fields } }); });
  await open(page, [agent], [agentType]);
  const face = page.getByTestId("node-agent");
  await expect(face.getByRole("combobox", { name: "Model" })).toContainText("remote-model");
  for (const label of ["Start", "Stop", "Restart"]) await face.getByRole("button", { name: label, exact: true }).click();
  expect(actions.filter((action) => action !== "models")).toEqual(["start", "stop", "restart"]);
  await face.getByRole("combobox", { name: "Model" }).selectOption("remote-model");
  await expect.poll(() => fields).toEqual({ model: "remote-model" });
  await page.evaluate(() => (window as unknown as { emit: (event: unknown) => void }).emit({ type: "state", machine: "nA", data: { id: "agent", state: { outputs: { session: { type: "session", value: { machine: "nA", sessionId: "agent" } } }, status: { state: "ok", message: "Restart to apply" } } } }));
  await expect(face.getByTestId("node-status")).toHaveText("Restart to apply");
  await face.getByRole("button", { name: "Restart", exact: true }).focus();
  await page.keyboard.press("Backspace");
  await expect(face).toBeVisible();
});

test("workspace browser navigates Windows drives and commits the folder", async ({ page }) => {
  const workspaceType = { name: "workspace", title: "Workspace", inputs: [{ name: "host", type: "host" }], outputs: [{ name: "workspace", type: "workspace" }], fields: [{ name: "path", widget: "path", label: "Folder" }] };
  const workspace = { ...agent, id: "workspace", type: "workspace", title: "Workspace", fields: { path: "" } };
  const paths: string[] = [];
  await page.route("**/nodes/workspace/call/browse", async (route) => {
    const path = route.request().postDataJSON().path;
    paths.push(path);
    await route.fulfill({ json: path === "" || path === "/" ? { path: "/", parent: null, entries: [{ name: "C:", dir: true }] } : { path: "C:\\", parent: "/", entries: [{ name: "work", dir: true }] } });
  });
  let saved: unknown;
  await page.route("**/nodes/workspace", async (route) => { saved = route.request().postDataJSON().fields; await route.fulfill({ json: { ...workspace, fields: saved } }); });
  await open(page, [workspace], [workspaceType]);
  await page.getByRole("button", { name: "Browse", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Browse" });
  await dialog.getByRole("button", { name: "C:", exact: true }).click();
  await expect.poll(() => paths.at(-1)).toBe("C:\\");
  await dialog.getByRole("button", { name: "Parent folder", exact: true }).click();
  await expect.poll(() => paths.at(-1)).toBe("/");
  await dialog.getByRole("button", { name: "C:", exact: true }).click();
  await dialog.getByRole("button", { name: "Use this folder", exact: true }).click();
  await expect.poll(() => saved).toEqual({ path: "C:\\" });
  await expect(dialog).not.toBeVisible();
});

test("workspace browser recovers when the saved folder no longer exists", async ({ page }) => {
  const workspaceType = { name: "workspace", title: "Workspace", inputs: [{ name: "host", type: "host" }], outputs: [{ name: "workspace", type: "workspace" }], fields: [{ name: "path", widget: "path", label: "Folder" }] };
  const workspace = { ...agent, id: "workspace", type: "workspace", title: "Workspace", fields: { path: "/home/me/deleted" } };
  await page.route("**/nodes/workspace/call/browse", async (route) => {
    const path = route.request().postDataJSON().path;
    if (path === "/home/me/deleted") await route.fulfill({ status: 422, json: { error: { message: "Cannot browse folder: no such file or directory" } } });
    else await route.fulfill({ json: { path: "/", parent: null, entries: [{ name: "home", dir: true }] } });
  });
  await open(page, [workspace], [workspaceType]);
  await page.getByRole("button", { name: "Browse", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Browse" });
  await expect(dialog.getByRole("alert")).toHaveText("Could not browse folders.");
  await dialog.getByRole("button", { name: "Browse from the top", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "home", exact: true })).toBeVisible();
});

test("agent action failures without a server message still show an error", async ({ page }) => {
  await page.route("**/nodes/agent/call/*", (route) => route.abort());
  await open(page, [agent], [agentType]);
  const face = page.getByTestId("node-agent");
  await face.getByRole("button", { name: "Start", exact: true }).click();
  await expect(face.getByRole("alert").filter({ hasText: "The change could not be saved." })).toBeVisible();
});
