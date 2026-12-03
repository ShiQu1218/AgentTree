import { expect, test, type Page, type WebSocketRoute } from "@playwright/test";

// A phone: narrow viewport, touch input, coarse pointer.
test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, deviceScaleFactor: 2 });

const self = { id: "nA", name: "alpha", dnsName: "alpha.example.ts.net", os: "windows", state: "online", self: true, version: "test", protocol: 2 };
const peer = { ...self, id: "nB", name: "beta", dnsName: "beta.example.ts.net", self: false };
const computer = (y: number) => ({ id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y } });
const terminalNode = { id: "term", type: "terminal", title: "Agent terminal", position: { x: 900, y: 600 }, fields: {}, inputs: { session: [{ machine: "nA", node: "agent", port: "session" }] } };
const agentState = { agent: { outputs: { session: { type: "session", value: { machine: "nB", sessionId: "abc" } } }, status: { state: "ok" } } };

/** Serves a fixed event stream, and tells the canvas whether it is the loopback canvas. */
async function open(page: Page, events: unknown[], info: Record<string, unknown>) {
  await page.route("**/api/v1/local/info", (route) => route.fulfill({ json: { id: "nA", name: "alpha", ...info } }));
  await page.route("**/api/v1/events", (route) =>
    route.fulfill({ contentType: "text/event-stream", body: (events as { type: string }[]).map((e) => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join("") }),
  );
  await page.goto("/");
}

const phoneEvents = [
  { type: "machines", data: [self, peer] },
  { type: "snapshot", machine: "nA", data: { nodes: [computer(0), terminalNode], states: agentState } },
  { type: "snapshot", machine: "nB", data: { nodes: [computer(400)] } },
  { type: "metrics", machine: "nA", data: { cpuPercent: 37.4, memoryUsedBytes: 4 * 1024 ** 3, memoryTotalBytes: 16 * 1024 ** 3, gpu: null } },
];

test("the canvas advertises a Home Screen app with icons", async ({ page, request }) => {
  await open(page, phoneEvents, { loopback: false });
  await expect(page.locator('link[rel="manifest"]')).toHaveAttribute("href", "/manifest.webmanifest");
  await expect(page.locator('meta[name="apple-mobile-web-app-capable"]')).toHaveAttribute("content", "yes");
  await expect(page.locator('meta[name="viewport"]')).toHaveAttribute("content", /viewport-fit=cover/);
  const manifest = await (await request.get("/manifest.webmanifest")).json();
  expect(manifest.display).toBe("standalone");
  for (const icon of manifest.icons as { src: string; type: string }[]) {
    const res = await request.get(icon.src);
    expect(res.ok(), icon.src).toBe(true);
    expect(res.headers()["content-type"]).toContain(icon.type.split("+")[0]);
  }
  expect((await request.get("/apple-touch-icon.png")).ok()).toBe(true);
});

test("a phone fits the screen without sideways scrolling, and the toolbar clears the brand", async ({ page }) => {
  await open(page, phoneEvents, { loopback: false });
  await expect(page.getByTestId("node-terminal")).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  const brand = (await page.locator(".brand").boundingBox())!;
  const toolbar = (await page.locator(".top-actions").boundingBox())!;
  expect(brand.x + brand.width <= toolbar.x || toolbar.y >= brand.y + brand.height).toBe(true);
  expect(toolbar.x + toolbar.width).toBeLessThanOrEqual(390);
});

test("a phone on the tailnet sees host-local settings read-only and no Connection settings", async ({ page }) => {
  await page.route("**/api/v1/m/nA/access/settings", (route) => route.fulfill({ json: { allowAccess: "on", folders: [], allowRemotePluginInstall: false } }));
  await page.route("**/api/v1/local/screen/settings", (route) => route.fulfill({ status: 403, json: { error: { code: "local_only", message: "no" } } }));
  await page.route("**/api/v1/local/elevation", (route) => route.fulfill({ status: 403, json: { error: { code: "local_only", message: "no" } } }));
  await open(page, phoneEvents, { loopback: false });
  await expect(page.getByRole("button", { name: "Plugins" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Connection" })).toHaveCount(0);
  const node = page.locator('[data-id="nA/computer"]');
  await node.getByText("Sharing & access", { exact: true }).tap();
  await expect(node.getByRole("combobox", { name: "Allow access" })).toBeDisabled();
  await expect(node.getByText("Allow screen view")).toHaveCount(0);
});

test("the loopback canvas offers the phone address with a QR code", async ({ page }) => {
  await page.route("**/api/v1/local/cloudflare", (route) => route.fulfill({ json: { machine: "nA", name: "alpha", configured: false, secretSet: false } }));
  await open(page, phoneEvents, { loopback: true, mobileUrl: "http://alpha.example.ts.net:7700/" });
  await page.getByRole("button", { name: "Connection" }).tap();
  const section = page.getByTestId("mobile-access");
  await expect(section.getByRole("textbox", { name: "Phone address" })).toHaveValue("http://alpha.example.ts.net:7700/");
  await expect(section.getByRole("img", { name: "QR code of the phone address" })).toBeVisible();
});

test("the node list shows live load and jumps to a node", async ({ page }) => {
  await open(page, phoneEvents, { loopback: false });
  await page.getByRole("button", { name: "Nodes", exact: true }).tap();
  const list = page.getByRole("dialog", { name: "Nodes" });
  await expect(list.getByRole("region", { name: "alpha" })).toContainText("CPU 37%");
  await expect(list.getByRole("region", { name: "beta" })).toContainText("Online");
  await list.getByRole("button", { name: "Agent terminal" }).tap();
  await expect(list).toBeHidden();
  const terminal = page.getByTestId("node-terminal");
  await expect.poll(async () => {
    const box = await terminal.boundingBox();
    return Boolean(box && box.x >= -1 && box.x + box.width <= 391 && box.y >= -1 && box.y + box.height <= 845);
  }).toBe(true);
});

test("one finger pans the canvas and two fingers zoom it", async ({ page }) => {
  await open(page, phoneEvents, { loopback: false });
  await expect(page.getByTestId("node-terminal")).toBeVisible();
  const viewport = page.locator(".react-flow__viewport");
  const transform = () => viewport.evaluate((el) => new DOMMatrix(getComputedStyle(el).transform));
  // Let the first fit-view finish.
  let last = "";
  await expect.poll(async () => { const now = (await transform()).toString(); const still = now === last; last = now; return still; }, { intervals: [150] }).toBe(true);
  const cdp = await page.context().newCDPSession(page);
  const touch = (type: "touchStart" | "touchMove" | "touchEnd", points: { x: number; y: number }[]) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints: points });

  const before = await transform();
  await touch("touchStart", [{ x: 200, y: 700 }]);
  for (let i = 1; i <= 5; i++) await touch("touchMove", [{ x: 200 - i * 20, y: 700 - i * 10 }]);
  await touch("touchEnd", []);
  const panned = await transform();
  expect(panned.e).toBeLessThan(before.e - 50);
  expect(panned.a).toBeCloseTo(before.a, 3);

  await touch("touchStart", [{ x: 180, y: 700 }, { x: 220, y: 700 }]);
  for (let i = 1; i <= 5; i++) await touch("touchMove", [{ x: 180 - i * 15, y: 700 }, { x: 220 + i * 15, y: 700 }]);
  await touch("touchEnd", []);
  expect((await transform()).a).toBeGreaterThan(panned.a * 1.2);
  // No browser context menu or page zoom took the gesture: the page itself is not scaled.
  expect(await page.evaluate(() => window.visualViewport?.scale ?? 1)).toBe(1);
});

test("the terminal key bar sends keys a soft keyboard lacks, and latches Ctrl", async ({ page }) => {
  const received: Buffer[] = [];
  let socket: WebSocketRoute | undefined;
  await page.routeWebSocket("**/api/v1/m/nB/sessions/abc/ws", (ws) => {
    socket = ws;
    ws.onMessage((message) => { if (Buffer.isBuffer(message)) received.push(message); });
    ws.send(Buffer.from("ready\r\n"));
  });
  await open(page, phoneEvents, { loopback: false });
  const terminal = page.getByTestId("node-terminal");
  await expect(terminal.locator(".xterm-accessibility-tree")).toContainText("ready");
  expect(socket).toBeDefined();
  const keys = terminal.getByRole("toolbar", { name: "Terminal keys" });
  await expect(keys).toBeVisible();
  const input = terminal.getByRole("textbox", { name: "Terminal", exact: true });
  await input.focus();

  for (const name of ["Escape", "Tab", "Ctrl+C", "ArrowUp", "ArrowLeft"]) await keys.getByRole("button", { name, exact: true }).tap();
  await expect.poll(() => Buffer.concat(received).toString()).toBe("\x1b\t\x03\x1b[A\x1b[D");
  // The bar keeps the focus on the terminal, so the soft keyboard stays open.
  await expect(input).toBeFocused();

  const ctrl = keys.getByRole("button", { name: "Ctrl", exact: true });
  await ctrl.tap();
  await expect(ctrl).toHaveAttribute("aria-pressed", "true");
  const sent = received.length;
  await page.keyboard.type("d");
  await expect.poll(() => Buffer.concat(received.slice(sent)).toString()).toBe("\x04");
  await expect(ctrl).toHaveAttribute("aria-pressed", "false");
  await page.keyboard.type("d");
  await expect.poll(() => Buffer.concat(received.slice(sent)).toString()).toBe("\x04d");
});

test("the remote screen pans on touch until control mode, then taps click and right-click", async ({ page }) => {
  const screenEvents = [
    { type: "machines", data: [{ ...self, id: "self" }] },
    {
      type: "snapshot",
      machine: "self",
      data: {
        nodes: [
          { ...computer(0) },
          { id: "view", type: "screen-view", title: "Screen view", fields: {}, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 0, y: 300 } },
        ],
        states: { computer: { outputs: { screen: { type: "screen", value: { machine: "self", supported: true, remoteDesktop: 1 } } }, status: { state: "ok" } } },
      },
    },
  ];
  const jpeg = Buffer.from("/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////wgALCAABAAEBAREA/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPxA=", "base64");
  const received: Record<string, unknown>[] = [];
  let control: WebSocketRoute | undefined;
  await page.route("**/api/v1/local/screen/settings", (route) => route.fulfill({ json: { allowScreenView: true, allowScreenControl: true, allowClipboard: false } }));
  await page.routeWebSocket("**/api/v1/m/self/screen/stream/ws", (ws) => {
    ws.send(JSON.stringify({ type: "hello", version: 1 }));
    ws.send(JSON.stringify({ type: "frame", width: 1, height: 1 }));
    ws.send(jpeg);
  });
  await page.routeWebSocket("**/api/v1/m/self/screen/control/ws", (ws) => {
    control = ws;
    ws.onMessage((msg) => { if (typeof msg === "string") received.push(JSON.parse(msg) as Record<string, unknown>); });
    ws.send(JSON.stringify({ type: "hello", version: 1, controlAllowed: true, clipboardAllowed: false }));
  });
  await open(page, screenEvents, { loopback: false });
  const image = page.getByRole("img", { name: "Screen view", exact: true });
  await expect(image).toBeVisible();
  await expect(page.getByRole("button", { name: "Control", exact: true })).toBeEnabled();
  await page.getByRole("button", { name: "Control", exact: true }).tap();
  await expect.poll(() => received.some((m) => m.type === "acquire")).toBe(true);
  control!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();

  const box = (await image.boundingBox())!;
  const center = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  const pointers = () => received.filter((m) => m.type === "pointer" && (m.kind === "down" || m.kind === "up"));

  // Pan mode: a tap is the canvas's, not a click on the remote computer.
  await page.touchscreen.tap(center.x, center.y);
  await page.waitForTimeout(300);
  expect(pointers()).toHaveLength(0);
  // ...and it keeps control: the tap did not move focus out of the screen.
  expect(received.some((m) => m.type === "release")).toBe(false);

  await page.getByRole("button", { name: "Touch: pan" }).tap();
  await expect(page.getByRole("button", { name: "Touch: control" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator(".screen-display")).toHaveCSS("touch-action", "none");
  await page.touchscreen.tap(center.x, center.y);
  await expect.poll(() => pointers().map((m) => `${m.kind}:${m.button}`)).toEqual(["down:0", "up:0"]);

  const right = page.getByRole("button", { name: "Right-click next tap" });
  await right.tap();
  await page.touchscreen.tap(center.x, center.y);
  await expect.poll(() => pointers().map((m) => `${m.kind}:${m.button}`)).toEqual(["down:0", "up:0", "down:2", "up:2"]);
  // One-shot: the next tap is a left click again, and no canvas menu (with Delete) opened.
  await expect(right).toHaveAttribute("aria-pressed", "false");
  await expect(page.getByRole("menu")).toHaveCount(0);
});
