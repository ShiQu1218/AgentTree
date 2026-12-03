import { test, expect, type Locator, type Page, type WebSocketRoute } from "@playwright/test";

const machine = { id: "nA", name: "alpha", dnsName: "alpha.ts.net", os: "windows", state: "online", self: true, version: "test", protocol: 2 };
const terminalType = { name: "terminal", title: "Terminal", face: "terminal", inputs: [{ name: "session", type: "session" }], outputs: [], fields: [] };
const terminalNode = { id: "term", type: "terminal", title: "Terminal", position: { x: 0, y: 0 }, fields: {}, inputs: { session: [{ machine: "nA", node: "agent", port: "session" }] } };

type Size = { cols: number; rows: number };

/**
 * Waits until the terminal is refit to its screen and the last resize sent matches what xterm
 * renders, then returns that resize. Layout changes (the "Connecting" status clearing, a zoom)
 * refit on the next animation frame, so a resize read any earlier can be stale.
 */
async function fittedSize(terminal: Locator, lastResize: () => Size | undefined): Promise<Size> {
  await expect(terminal.getByRole("status")).toBeEmpty();
  let last: Size | undefined;
  await expect(async () => {
    const view = await terminal.evaluate((node) => {
      const screen = node.querySelector(".terminal-screen")!.getBoundingClientRect();
      const text = node.querySelector(".xterm-screen")!.getBoundingClientRect();
      // xterm sizes a cell from this span of 32 "W"s, so it gives the rendered column count exactly.
      const cellWidth = node.querySelector(".xterm-char-measure-element")!.getBoundingClientRect().width / 32;
      const rows = node.querySelector(".xterm-rows")!.childElementCount;
      return { gapX: screen.width - text.width, gapY: screen.height - text.height, cellWidth, cellHeight: text.height / rows, cols: Math.round(text.width / cellWidth), rows };
    });
    last = lastResize();
    expect(last).toEqual(expect.objectContaining({ cols: view.cols, rows: view.rows }));
    // FitAddon truncates the host size to whole pixels, so up to one cell plus a pixel is left over.
    expect(view.gapX).toBeGreaterThanOrEqual(0);
    expect(view.gapX).toBeLessThan(view.cellWidth + 1);
    expect(view.gapY).toBeGreaterThanOrEqual(0);
    expect(view.gapY).toBeLessThan(view.cellHeight + 1);
  }).toPass({ timeout: 5_000 });
  return last!;
}

async function open(page: Page, started = true) {
  const events = [
    { type: "machines", data: [machine] },
    { type: "snapshot", machine: "nA", data: { nodes: [terminalNode], types: [terminalType], states: started ? { agent: { outputs: { session: { type: "session", value: { machine: "nB", sessionId: "abc" } } }, status: { state: "ok" } } } : {} } },
  ];
  await page.route("**/api/v1/events", (route) => route.fulfill({ contentType: "text/event-stream", body: events.map((e) => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join("") }));
  await page.goto("/");
}

test("terminal sends keys and resize, reconnects with fresh replay, and shows exit", async ({ page }) => {
  const sockets: WebSocketRoute[] = [];
  const received: (string | Buffer)[] = [];
  let replay = false;
  await page.routeWebSocket("**/api/v1/m/nB/sessions/abc/ws", (ws) => {
    sockets.push(ws);
    ws.onMessage((message) => received.push(message));
    ws.send(Buffer.from(`\x1b[32m${replay ? "REPLAY台灣Ａ" : "FIRST台灣Ａ"}\x1b[0m\r\n`));
  });
  await open(page);
  const terminal = page.getByTestId("node-terminal");
  await expect(terminal.locator(".xterm-accessibility-tree")).toContainText("FIRST台灣Ａ");
  // A bare "monospace" can resolve to a CJK font and spread the letters apart.
  expect(await terminal.locator(".xterm-rows").evaluate((el) => getComputedStyle(el).fontFamily)).toMatch(/^Consolas,/);
  await terminal.getByRole("textbox", { name: "Terminal", exact: true }).focus();
  await page.keyboard.type("hello");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Control+c");
  await page.keyboard.press("Backspace");
  await expect.poll(() => Buffer.concat(received.filter(Buffer.isBuffer)).toString()).toContain("hello\x1b[D\x1b[Z\x03\x7f");
  await expect(terminal).toBeVisible();
  const pasteStart = received.length;
  await terminal.getByRole("textbox", { name: "Terminal", exact: true }).evaluate((el) => {
    const data = new DataTransfer(); data.setData("text/plain", "中".repeat(24000));
    el.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true }));
  });
  await expect.poll(() => Buffer.concat(received.slice(pasteStart).filter(Buffer.isBuffer)).byteLength).toBe(72000);
  expect(received.slice(pasteStart).filter(Buffer.isBuffer).every((b) => b.byteLength <= 65536)).toBe(true);
  await page.keyboard.press("Control+Shift+F6");
  await expect(page.locator('[data-id="nA/term"]')).toBeFocused();
  await expect.poll(() => received.filter((v) => typeof v === "string").some((v) => JSON.parse(v as string).type === "resize")).toBe(true);
  // Select the node and use its actual resize handle.
  await terminal.locator("header").click();
  const handle = page.locator(".react-flow__resize-control.bottom.right");
  const box = await handle.boundingBox();
  expect(box).not.toBeNull();
  const before = received.length;
  await page.mouse.move(box!.x + box!.width / 2, box!.y + box!.height / 2);
  await page.mouse.down();
  await page.mouse.move(box!.x + 100, box!.y + 80, { steps: 8 });
  await page.mouse.up();
  await expect.poll(() => received.slice(before).some((v) => typeof v === "string" && JSON.parse(v).type === "resize")).toBe(true);
  const initialSockets = sockets.length;
  replay = true;
  sockets.at(-1)!.close({ code: 1012, reason: "test reconnect" });
  await expect.poll(() => sockets.length).toBe(initialSockets + 1);
  await expect(terminal.locator(".xterm-accessibility-tree")).toContainText("REPLAY台灣Ａ");
  await expect(terminal.locator(".xterm-accessibility-tree")).not.toContainText("FIRST");
  sockets.at(-1)!.send(JSON.stringify({ type: "exit", code: 7 }));
  sockets.at(-1)!.close();
  await expect(terminal.getByRole("status")).toHaveText("Exited (7)");
  await page.waitForTimeout(1200);
  expect(sockets).toHaveLength(initialSockets + 1);
});

test("IME input after moving the cursor left sends the composed text", async ({ page }) => {
  const received: Buffer[] = [];
  await page.routeWebSocket("**/api/v1/m/nB/sessions/abc/ws", (ws) => {
    ws.onMessage((message) => { if (Buffer.isBuffer(message)) received.push(message); });
  });
  await open(page);
  const terminal = page.getByTestId("node-terminal");
  await terminal.getByRole("textbox", { name: "Terminal", exact: true }).focus();
  await page.keyboard.type("hello");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("ArrowLeft");
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Input.imeSetComposition", { text: "中文", selectionStart: 2, selectionEnd: 2 });
  await cdp.send("Input.insertText", { text: "中文" });
  await expect.poll(() => Buffer.concat(received).toString()).toContain("hello\x1b[D\x1b[D中文");
});

test("mouse clicks map to the cell under the pointer when the canvas is zoomed", async ({ page }) => {
  const received: (string | Buffer)[] = [];
  await page.routeWebSocket("**/api/v1/m/nB/sessions/abc/ws", (ws) => {
    ws.onMessage((message) => received.push(message));
    ws.send(Buffer.from("READY\x1b[?1000h\x1b[?1006h"));
  });
  await open(page);
  const terminal = page.getByTestId("node-terminal");
  await expect(terminal.locator(".xterm-accessibility-tree")).toContainText("READY");
  await page.getByRole("button", { name: "Zoom Out" }).click();
  await page.getByRole("button", { name: "Zoom Out" }).click();
  const resizes = () => received.filter((v): v is string => typeof v === "string").map((v) => JSON.parse(v)).filter((m) => m.type === "resize");
  const { cols, rows } = await fittedSize(terminal, () => resizes().at(-1));
  const box = (await terminal.locator(".xterm-screen").boundingBox())!;
  const mouseStart = received.length;
  await page.mouse.click(box.x + box.width * 0.75, box.y + box.height * 0.75);
  await expect.poll(() => Buffer.concat(received.slice(mouseStart).filter(Buffer.isBuffer)).toString()).toMatch(/\x1b\[<0;\d+;\d+M/);
  const [, col, row] = Buffer.concat(received.slice(mouseStart).filter(Buffer.isBuffer)).toString().match(/\x1b\[<0;(\d+);(\d+)M/)!.map(Number);
  expect(Math.abs(col - Math.ceil(cols * 0.75))).toBeLessThanOrEqual(1);
  expect(Math.abs(row - Math.ceil(rows * 0.75))).toBeLessThanOrEqual(1);
});

test("an unwired or unstarted terminal shows its state without connecting", async ({ page }) => {
  let connected = false;
  await page.routeWebSocket("**/sessions/**/ws", () => { connected = true; });
  await open(page, false);
  await expect(page.getByTestId("node-terminal").getByRole("status")).toHaveText("Not started");
  expect(connected).toBe(false);
});

test("terminal columns and rows fill the node, with room for a full agent header", async ({ page }) => {
  const resizes: { cols: number; rows: number }[] = [];
  await page.routeWebSocket("**/api/v1/m/nB/sessions/abc/ws", (ws) => {
    ws.onMessage((message) => { if (typeof message === "string" && JSON.parse(message).type === "resize") resizes.push(JSON.parse(message)); });
  });
  await open(page);
  const terminal = page.getByTestId("node-terminal");
  // xterm's overlay scrollbar used to take a column strip; now at most a part of one cell is left.
  const last = await fittedSize(terminal, () => resizes.at(-1));
  // Linux CI lacks Consolas, and its fallback font has wider cells.
  expect(last.cols).toBeGreaterThanOrEqual(90);
  expect(last.rows).toBeGreaterThanOrEqual(28);
});
