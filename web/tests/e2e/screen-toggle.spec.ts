import { test, expect, type WebSocketRoute } from "@playwright/test";

for (const mode of ["legacy", "jpeg", "gpu", "direct"] as const) {
  test(`screen switch stops ${mode}, persists off, and resumes without control`, async ({ page }) => {
    let view = { id: "view", type: "screen-view", title: "Screen view", fields: {} as Record<string, unknown>, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 340, y: 0 } };
    await page.addInitScript(({ view, remote }) => {
      Object.assign(window, { EventSource: class {
        listeners: Record<string, ((e: { data: string }) => void)[]> = {};
        onopen: (() => void) | null = null;
        constructor() {
          setTimeout(() => {
            this.onopen?.();
            const emit = (type: string, event: unknown) => this.listeners[type]?.forEach((fn) => fn({ data: JSON.stringify(event) }));
            emit("machines", { type: "machines", data: [{ id: "self", name: "Computer", os: "windows", state: "online", self: true, protocol: 2 }] });
            emit("snapshot", { type: "snapshot", machine: "self", data: {
              nodes: [{ id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } }, { ...view, fields: { enabled: localStorage.getItem("test-screen-enabled") !== "false" } }],
              states: { computer: { outputs: { screen: { type: "screen", value: { machine: "self", supported: true, ...(remote ? { remoteDesktop: 1 } : {}) } } }, status: { state: "ok" } } },
            } });
          }, 0);
        }
        addEventListener(type: string, fn: (e: { data: string }) => void) { (this.listeners[type] ??= []).push(fn); }
        close() {}
      } });
    }, { view, remote: mode !== "legacy" });
    await page.route("**/api/v1/local/screen/settings", (route) => route.fulfill({ json: { allowScreenView: true, allowScreenControl: true, allowClipboard: true } }));
    const patches: unknown[] = [];
    await page.route("**/api/v1/m/self/nodes/view", async (route) => {
      const patch = route.request().postDataJSON();
      patches.push(patch);
      view = { ...view, fields: { ...view.fields, ...patch.fields } };
      await page.evaluate((enabled) => localStorage.setItem("test-screen-enabled", String(enabled)), view.fields.enabled);
      await route.fulfill({ json: view });
    });
    let opened = 0, closed = 0, videoOpened = false;
    let stream: WebSocketRoute | undefined, control: WebSocketRoute | undefined;
    const received: Record<string, unknown>[] = [];
    await page.routeWebSocket("**/screen/*/ws*", (ws) => {
      opened++;
      ws.onClose(() => { closed++; });
      if (ws.url().includes("/video/")) videoOpened = true;
      if (ws.url().includes("/control/")) {
        control = ws;
        ws.send(JSON.stringify({ type: "hello", version: 1, controlAllowed: true, clipboardAllowed: true }));
        ws.onMessage((message) => { if (typeof message === "string") received.push(JSON.parse(message)); });
      } else if (!ws.url().includes("/video/")) {
        stream = ws;
      }
    });
    // The legacy route has no stream segment.
    await page.routeWebSocket("**/screen/ws", (ws) => {
      opened++;
      stream = ws;
      ws.onClose(() => { closed++; });
    });
    await page.goto("/");
    const enabled = page.getByRole("checkbox", { name: "Enabled", exact: true });
    await expect(enabled).toBeChecked();
    await expect.poll(() => Boolean(stream)).toBe(true);
    if (mode === "gpu" || mode === "direct") {
      if (mode === "gpu") await page.getByRole("checkbox", { name: "Low latency", exact: true }).uncheck();
      else {
        await page.getByRole("spinbutton", { name: "Stream width" }).fill("256");
        await page.getByRole("spinbutton", { name: "Stream height" }).fill("144");
      }
      await page.getByRole("button", { name: "Apply GPU video" }).click();
      await expect(page.locator(mode === "gpu" ? "video" : ".screen-display canvas")).toHaveCount(1);
      await expect.poll(() => videoOpened).toBe(true);
    } else if (mode === "jpeg") {
      const jpeg = await page.evaluate(() => {
        const c = document.createElement("canvas"); c.width = 16; c.height = 9;
        return c.toDataURL("image/jpeg").split(",")[1];
      });
      stream!.send(JSON.stringify({ type: "hello", version: 1 }));
      stream!.send(JSON.stringify({ type: "frame", width: 1600, height: 900 }));
      stream!.send(Buffer.from(jpeg, "base64"));
      await expect(page.getByRole("img", { name: "Screen view", exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Control", exact: true }).click();
      control!.send(JSON.stringify({ type: "control", state: "granted" }));
      await expect(page.getByText("Controlling", { exact: true })).toBeVisible();
      await page.keyboard.down("Control");
    }
    await enabled.click();
    await expect(enabled).not.toBeChecked();
    await expect(page.getByText("Screen view is off.", { exact: true })).toBeVisible();
    await expect.poll(() => closed).toBe(opened);
    await expect(page.locator(".screen-display")).toHaveCount(0);
    expect(patches).toEqual([{ fields: { enabled: false } }]);
    if (mode === "jpeg") {
      expect(received).toContainEqual({ type: "key", code: "ControlLeft", down: false });
      expect(received).toContainEqual({ type: "release" });
      await page.keyboard.up("Control");
    }
    const before = opened;
    await page.waitForTimeout(2200);
    expect(opened).toBe(before);
    await page.reload();
    await expect(enabled).not.toBeChecked();
    expect(opened).toBe(before);
    await enabled.click();
    await expect.poll(() => opened).toBeGreaterThan(before);
    expect(patches).toEqual([{ fields: { enabled: false } }, { fields: { enabled: true } }]);
    await expect(page.getByRole("button", { name: "Control", exact: true })).toBeDisabled();
    expect(received.filter((m) => m.type === "acquire")).toHaveLength(mode === "jpeg" ? 1 : 0);
  });
}
