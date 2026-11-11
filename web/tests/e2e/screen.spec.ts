import { expect, test, type WebSocketRoute } from "@playwright/test";

test("screen frames update, release object URLs, resize, and clear on lost signal", async ({ page }) => {
  await page.addInitScript(() => {
    const listeners: Record<string, ((event: { data: string }) => void)[]> = {};
    const emit = (event: { type: string; [key: string]: unknown }) => {
      for (const listener of listeners[event.type] ?? []) listener({ data: JSON.stringify(event) });
    };
    Object.assign(window, {
      EventSource: class {
        onopen: (() => void) | null = null;
        constructor() {
          setTimeout(() => {
            this.onopen?.();
            emit({ type: "machines", data: [{ id: "self", name: "Computer", dnsName: "self", os: "windows", state: "online", self: true, version: "test", protocol: 2 }] });
            emit({ type: "snapshot", machine: "self", data: {
              nodes: [
                { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } },
                { id: "view", type: "screen-view", title: "Screen view", fields: {}, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 340, y: 0 } },
              ],
              states: { computer: { outputs: { screen: { type: "screen", value: { machine: "self", supported: true } } }, status: { state: "ok" } } },
            } });
          }, 0);
        }
        addEventListener(type: string, listener: (event: { data: string }) => void) { (listeners[type] ??= []).push(listener); }
        close() {}
      },
      __screenState: (supported: boolean | null) => emit({ type: "state", machine: "self", data: { id: "computer", state: { outputs: supported === null ? {} : { screen: { type: "screen", value: { machine: "self", supported } } }, status: { state: "ok" } } } }),
      __revoked: [] as string[],
    });
    const revoke = URL.revokeObjectURL.bind(URL);
    URL.revokeObjectURL = (url: string) => { (window as unknown as { __revoked: string[] }).__revoked.push(url); revoke(url); };
  });
  let allowed = true;
  await page.route("**/api/v1/local/screen/settings", async (route) => {
    if (route.request().method() === "PATCH") allowed = route.request().postDataJSON().allowScreenView;
    await route.fulfill({ json: { allowScreenView: allowed } });
  });
  let socket: WebSocketRoute | undefined;
  await page.routeWebSocket("**/api/v1/m/self/screen/ws", (ws) => { socket = ws; });
  await page.goto("/");
  await expect.poll(() => !!socket).toBe(true);
  const image = page.getByRole("img", { name: "Screen view", exact: true });
  const jpeg = async (width: number) => {
    const data = await page.evaluate((w) => {
      const canvas = document.createElement("canvas"); canvas.width = w; canvas.height = 2;
      canvas.getContext("2d")!.fillRect(0, 0, w, 2);
      return canvas.toDataURL("image/jpeg").split(",")[1];
    }, width);
    return Buffer.from(data, "base64");
  };
  socket!.send(await jpeg(2));
  await expect(image).toBeVisible();
  await expect.poll(() => image.evaluate((img) => (img as HTMLImageElement).naturalWidth)).toBe(2);
  const first = await image.getAttribute("src");
  socket!.send(await jpeg(4));
  await expect.poll(() => image.evaluate((img) => (img as HTMLImageElement).naturalWidth)).toBe(4);
  expect(await image.getAttribute("src")).not.toBe(first);
  await expect.poll(() => page.evaluate(() => (window as unknown as { __revoked: string[] }).__revoked.length)).toBe(1);
  const panel = page.locator(".screen-display");
  const box = await panel.boundingBox();
  if (!box) throw new Error("missing screen panel");
  await page.mouse.move(box.x + box.width - 3, box.y + box.height - 3);
  await page.mouse.down(); await page.mouse.move(box.x + box.width + 80, box.y + box.height + 40, { steps: 5 }); await page.mouse.up();
  expect((await panel.boundingBox())!.width).toBeGreaterThan(box.width);
  const nodeBox = await page.getByTestId("node-screen").boundingBox();
  expect(nodeBox!.width).toBeGreaterThan((await panel.boundingBox())!.width);
  await page.evaluate(() => (window as unknown as { __screenState: (supported: boolean | null) => void }).__screenState(false));
  await expect(page.getByText("Not supported on this system", { exact: true })).toBeVisible();
  await expect(image).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => (window as unknown as { __revoked: string[] }).__revoked.length)).toBe(2);
  await page.evaluate(() => (window as unknown as { __screenState: (supported: boolean | null) => void }).__screenState(null));
  await expect(page.getByText("No signal", { exact: true })).toBeVisible();
  await page.getByRole("checkbox", { name: "Allow screen view", exact: true }).uncheck();
  await expect.poll(() => allowed).toBe(false);
});
