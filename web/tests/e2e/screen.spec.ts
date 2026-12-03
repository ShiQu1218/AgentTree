import { expect, test, type Page, type WebSocketRoute } from "@playwright/test";

// These tests use this computer's own canvas, which the daemon reports as the loopback viewer;
// a test that serves its own answer registers it later, and later routes take precedence.
test.beforeEach(async ({ page }) => {
  await page.route("**/api/v1/local/info", (route) => route.fulfill({ json: { loopback: true } }));
});

async function makeJpeg(page: Page, width: number, height = 2): Promise<Buffer> {
  const data = await page.evaluate(
    ({ w, h }) => {
      const canvas = document.createElement("canvas");
      canvas.width = w;
      canvas.height = h;
      canvas.getContext("2d")!.fillRect(0, 0, w, h);
      return canvas.toDataURL("image/jpeg").split(",")[1];
    },
    { w: width, h: height },
  );
  return Buffer.from(data, "base64");
}

/**
 * Opens the page with a remote-desktop stream and control socket that are ready to control.
 * React StrictMode mounts effects twice in dev, so the page first opens a socket pair it closes at once;
 * every socket that connects during startup gets the hello and frame, and the last (live) pair is returned.
 */
async function openRemoteDesktop(page: Page, frame: { width: number; height: number; jpeg: Buffer }) {
  let stream: WebSocketRoute | undefined;
  let control: WebSocketRoute | undefined;
  let startup = true;
  const received: Record<string, unknown>[] = [];
  await page.routeWebSocket("**/api/v1/m/self/screen/stream/ws", (ws) => {
    stream = ws;
    if (!startup) return;
    ws.send(JSON.stringify({ type: "hello", version: 1 }));
    ws.send(JSON.stringify({ type: "frame", width: frame.width, height: frame.height }));
    ws.send(frame.jpeg);
  });
  await page.routeWebSocket("**/api/v1/m/self/screen/control/ws", (ws) => {
    control = ws;
    ws.onMessage((msg) => {
      if (typeof msg === "string") received.push(JSON.parse(msg) as Record<string, unknown>);
    });
    if (startup) ws.send(JSON.stringify({ type: "hello", version: 1, controlAllowed: true, clipboardAllowed: true }));
  });
  await page.goto("/");
  // Enabled needs the hello and a frame on the live pair, which connects after the discarded one.
  await expect(page.getByRole("button", { name: "Control", exact: true })).toBeEnabled();
  startup = false;
  return { stream: stream!, control: control!, received };
}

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
            emit({
              type: "machines",
              data: [{ id: "self", name: "Computer", dnsName: "self", os: "windows", state: "online", self: true, version: "test", protocol: 2 }],
            });
            emit({
              type: "snapshot",
              machine: "self",
              data: {
                nodes: [
                  { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } },
                  { id: "view", type: "screen-view", title: "Screen view", fields: {}, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 340, y: 0 } },
                ],
                states: {
                  computer: {
                    outputs: { screen: { type: "screen", value: { machine: "self", supported: true } } },
                    status: { state: "ok" },
                  },
                },
              },
            });
          }, 0);
        }
        addEventListener(type: string, listener: (event: { data: string }) => void) {
          (listeners[type] ??= []).push(listener);
        }
        close() {}
      },
      __screenState: (supported: boolean | null) =>
        emit({
          type: "state",
          machine: "self",
          data: {
            id: "computer",
            state: {
              outputs: supported === null ? {} : { screen: { type: "screen", value: { machine: "self", supported } } },
              status: { state: "ok" },
            },
          },
        }),
      __revoked: [] as string[],
    });
    const revoke = URL.revokeObjectURL.bind(URL);
    URL.revokeObjectURL = (url: string) => {
      (window as unknown as { __revoked: string[] }).__revoked.push(url);
      revoke(url);
    };
  });
  let settings = { allowScreenView: true, allowScreenControl: false, allowClipboard: false };
  await page.route("**/api/v1/local/screen/settings", async (route) => {
    if (route.request().method() === "PATCH") {
      settings = { ...settings, ...route.request().postDataJSON() };
    }
    await route.fulfill({ json: settings });
  });
  let socket: WebSocketRoute | undefined;
  await page.routeWebSocket("**/api/v1/m/self/screen/ws", (ws) => {
    socket = ws;
  });
  await page.goto("/");
  await expect.poll(() => !!socket).toBe(true);
  await expect(page.getByText("Read-only (legacy)", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Control", exact: true })).toBeDisabled();

  const image = page.getByRole("img", { name: "Screen view", exact: true });
  socket!.send(await makeJpeg(page, 2));
  await expect(image).toBeVisible();
  await expect.poll(() => image.evaluate((img) => (img as HTMLImageElement).naturalWidth)).toBe(2);
  const first = await image.getAttribute("src");
  socket!.send(await makeJpeg(page, 4));
  await expect.poll(() => image.evaluate((img) => (img as HTMLImageElement).naturalWidth)).toBe(4);
  expect(await image.getAttribute("src")).not.toBe(first);
  await expect.poll(() => page.evaluate(() => (window as unknown as { __revoked: string[] }).__revoked.length)).toBe(1);

  const panel = page.locator(".screen-display");
  const box = await panel.boundingBox();
  if (!box) throw new Error("missing screen panel");
  await page.mouse.move(box.x + box.width - 3, box.y + box.height - 3);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width + 80, box.y + box.height + 40, { steps: 5 });
  await page.mouse.up();
  // The resizer's drag updates React state outside a React event, so the render can land after mouse.up returns.
  await expect.poll(async () => (await panel.boundingBox())!.width).toBeGreaterThan(box.width);
  const nodeBox = await page.getByTestId("node-screen").boundingBox();
  expect(nodeBox!.width).toBeGreaterThan((await panel.boundingBox())!.width);

  await page.evaluate(() => (window as unknown as { __screenState: (supported: boolean | null) => void }).__screenState(false));
  await expect(page.getByText("Not supported on this system", { exact: true })).toBeVisible();
  await expect(image).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => (window as unknown as { __revoked: string[] }).__revoked.length)).toBe(2);
  await page.evaluate(() => (window as unknown as { __screenState: (supported: boolean | null) => void }).__screenState(null));
  await expect(page.getByText("No signal", { exact: true })).toBeVisible();

  // Screen permissions sit in the computer's folded "Sharing & access" section.
  await page.getByTestId("node-computer").getByText("Sharing & access", { exact: true }).click();
  await page.getByRole("checkbox", { name: "Allow remote control", exact: true }).check();
  await expect.poll(() => settings.allowScreenControl).toBe(true);
  await page.getByRole("checkbox", { name: "Allow clipboard sharing", exact: true }).check();
  await expect.poll(() => settings.allowClipboard).toBe(true);
  await page.getByRole("checkbox", { name: "Allow screen view", exact: true }).uncheck();
  await expect.poll(() => settings.allowScreenView).toBe(false);
});

test("remote desktop stream metadata+frame pairing, input events, IME, and focus/revoke release", async ({ page }) => {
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
            emit({
              type: "machines",
              data: [{ id: "self", name: "Computer", dnsName: "self", os: "windows", state: "online", self: true, version: "test", protocol: 2 }],
            });
            emit({
              type: "snapshot",
              machine: "self",
              data: {
                nodes: [
                  { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } },
                  { id: "view", type: "screen-view", title: "Screen view", fields: {}, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 340, y: 0 } },
                ],
                states: {
                  computer: {
                    outputs: { screen: { type: "screen", value: { machine: "self", supported: true, remoteDesktop: 1 } } },
                    status: { state: "ok" },
                  },
                },
              },
            });
          }, 0);
        }
        addEventListener(type: string, listener: (event: { data: string }) => void) {
          (listeners[type] ??= []).push(listener);
        }
        close() {}
      },
    });
  });

  await page.route("**/api/v1/local/screen/settings", async (route) => {
    await route.fulfill({ json: { allowScreenView: true, allowScreenControl: true, allowClipboard: true } });
  });

  // A 4:1 frame leaves prominent top/bottom letterbox bars inside the 480x276 img box.
  const { stream: streamWs, control: controlWs, received } = await openRemoteDesktop(page, { width: 1600, height: 400, jpeg: await makeJpeg(page, 16, 4) });

  const image = page.getByRole("img", { name: "Screen view", exact: true });
  await expect(image).toBeVisible();
  const imgBox = await image.boundingBox();
  if (!imgBox) throw new Error("missing image box");

  // Click in the top letterbox black bar (y = imgBox.y + 4 is above the 480x120 active image centered in 480x276)
  await page.mouse.click(imgBox.x + imgBox.width / 2, imgBox.y + 4);
  expect(received).toHaveLength(0);

  // Click in the center of the active image -> sends acquire and buffers initial click until granted
  await page.mouse.click(imgBox.x + imgBox.width / 2, imgBox.y + imgBox.height / 2);
  await expect.poll(() => received.some((m) => m.type === "acquire")).toBe(true);
  expect(received.filter((m) => m.type === "pointer")).toHaveLength(0);

  // Grant control -> flushes initial click (down + up) exactly once
  controlWs!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();
  await expect.poll(() => image.evaluate((el) => getComputedStyle(el).cursor)).toBe("none");

  // The host sends the cursor separately: while controlling, the browser draws the remote shape itself and the
  // overlay stays hidden.
  const cursorPng = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 32;
    canvas.height = 32;
    canvas.getContext("2d")!.fillRect(0, 0, 32, 32);
    return canvas.toDataURL("image/png").split(",")[1];
  });
  controlWs!.send(JSON.stringify({ type: "cursor-shape", id: 7, png: cursorPng, hotX: 1, hotY: 2, width: 32, height: 32 }));
  controlWs!.send(JSON.stringify({ type: "cursor", id: 7, x: 0.5, y: 0.5, visible: true }));
  await expect.poll(() => image.evaluate((el) => getComputedStyle(el).cursor)).toContain("url(");
  await expect(page.locator(".screen-remote-cursor")).toBeHidden();
  controlWs!.send(JSON.stringify({ type: "cursor", id: 7, x: 0.5, y: 0.5, visible: false }));
  await expect.poll(() => image.evaluate((el) => getComputedStyle(el).cursor)).toBe("none");
  controlWs!.send(JSON.stringify({ type: "cursor", id: 7, x: 0.5, y: 0.5, visible: true }));
  await expect.poll(() => received.filter((m) => m.type === "pointer").length).toBe(2);
  const firstClick = received.filter((m) => m.type === "pointer");
  expect(firstClick[0]).toMatchObject({ type: "pointer", kind: "down", button: 0, width: 1600, height: 400 });
  expect(firstClick[1]).toMatchObject({ type: "pointer", kind: "up", button: 0, width: 1600, height: 400 });
  expect(firstClick[0].x).toBeCloseTo(0.5, 1);
  expect(firstClick[0].y).toBeCloseTo(0.5, 1);

  // Wheel event inside active image
  await page.mouse.move(imgBox.x + imgBox.width / 2, imgBox.y + imgBox.height / 2);
  await page.mouse.wheel(0, -120);
  await expect.poll(() => received.some((m) => m.type === "wheel" && m.dy === -120)).toBe(true);

  // Right-click goes to the remote computer and must not open the canvas node menu.
  await page.mouse.click(imgBox.x + imgBox.width / 2, imgBox.y + imgBox.height / 2, { button: "right" });
  await expect.poll(() => received.filter((m) => m.type === "pointer" && m.button === 2).map((m) => m.kind)).toEqual(["down", "up"]);
  await expect(page.getByText("Delete node", { exact: true })).toHaveCount(0);

  // UIPI-blocked input (elevated window on the host) shows a hint but keeps control.
  controlWs!.send(JSON.stringify({ type: "error", code: "input_blocked", message: "blocked" }));
  await expect(page.getByRole("alert")).toContainText("Task Manager");
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();

  // Keyboard keydown/keyup and IME composition without duplicate key input
  await page.keyboard.down("ShiftLeft");
  await page.keyboard.press("KeyA");
  await page.keyboard.up("ShiftLeft");
  await expect
    .poll(() =>
      received.filter((m) => m.type === "key").map((m) => `${m.code}:${m.down ? "down" : "up"}`),
    )
    .toEqual(["ShiftLeft:down", "KeyA:down", "KeyA:up", "ShiftLeft:up"]);

  await page.locator(".screen-display").evaluate((el) => {
    el.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
    el.dispatchEvent(new KeyboardEvent("keydown", { code: "KeyA", key: "Process", isComposing: true, bubbles: true }));
    el.dispatchEvent(new CompositionEvent("compositionend", { data: "臺灣😀", bubbles: true }));
  });
  await expect.poll(() => received.find((m) => m.type === "text")).toEqual({ type: "text", text: "臺灣😀" });
  expect(received.filter((m) => m.type === "key")).toHaveLength(4);

  // Hold a key and trigger window blur -> releases held key (no stuck key) and sends release
  await page.keyboard.down("ControlLeft");
  await expect.poll(() => received.some((m) => m.type === "key" && m.code === "ControlLeft" && m.down === true)).toBe(true);
  await page.evaluate(() => window.dispatchEvent(new Event("blur")));
  await expect
    .poll(() => received.some((m) => m.type === "key" && m.code === "ControlLeft" && m.down === false))
    .toBe(true);
  await expect.poll(() => received.some((m) => m.type === "release")).toBe(true);
  await expect(page.getByText("Read-only", { exact: true })).toBeVisible();

  // View-only: the overlay shows the remote cursor at the reported position, offset by its hotspot and scaled
  // with the image (the frame is width-limited, so the scale is image width / 1600).
  const overlay = page.locator(".screen-remote-cursor");
  await expect(overlay).toBeVisible();
  await expect.poll(async () => {
    const o = await overlay.boundingBox();
    const i = await image.boundingBox();
    if (!o || !i) return null;
    const scale = i.width / 1600; // the 4:1 frame is width-limited inside the display
    return [o.x + 1 * scale - (i.x + i.width / 2), o.width - 32 * scale];
  }).toEqual([expect.closeTo(0, 0), expect.closeTo(0, 0)]);
  controlWs!.send(JSON.stringify({ type: "cursor", id: 7, x: 0.5, y: 0.5, visible: false }));
  await expect(overlay).toBeHidden();

  // Re-acquire control, test drag across boundary clamping pointerup to 0..1, original size toggle, and server busy/disconnect
  controlWs!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect.poll(() => received.filter((m) => m.type === "release").length).toBeGreaterThan(1);
  await expect(page.getByText("Read-only", { exact: true })).toBeVisible();
  received.length = 0;
  await page.getByRole("button", { name: "Control", exact: true }).click();
  await expect.poll(() => received.some((m) => m.type === "acquire")).toBe(true);
  controlWs!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();

  // Drag from center to outside bottom-right of image -> pointerup is still sent and clamped to 1,1
  await page.mouse.move(imgBox.x + imgBox.width / 2, imgBox.y + imgBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(imgBox.x + imgBox.width + 100, imgBox.y + imgBox.height + 100, { steps: 3 });
  await page.mouse.up();
  await expect
    .poll(() => received.find((m) => m.type === "pointer" && m.kind === "up"))
    .toMatchObject({ type: "pointer", kind: "up", button: 0, x: 1, y: 1, width: 1600, height: 400 });

  // Special keys send ordered chord down/up messages
  received.length = 0;
  await page.getByRole("button", { name: "Alt+Tab", exact: true }).click();
  await expect
    .poll(() => received.filter((m) => m.type === "key").map((m) => `${m.code}:${m.down ? "down" : "up"}`))
    .toEqual(["AltLeft:down", "Tab:down", "Tab:up", "AltLeft:up"]);

  // Toggle Original size and back to Fit to window
  await page.getByRole("button", { name: "Original size", exact: true }).click();
  await expect(page.locator(".screen-display")).toHaveClass(/scale-original/);
  await page.getByRole("button", { name: "Fit to window", exact: true }).click();
  await expect(page.locator(".screen-display")).toHaveClass(/scale-fit/);

  // Focus leaving toolbar button to outside ScreenFace must release control
  await page.getByRole("button", { name: "Original size", exact: true }).evaluate((btn) => {
    btn.focus();
    btn.dispatchEvent(new FocusEvent("focusout", { bubbles: true, relatedTarget: document.body }));
  });
  await expect.poll(() => received.some((m) => m.type === "release")).toBe(true);
  await expect(page.getByText("Read-only", { exact: true })).toBeVisible();

  // Re-acquire control to verify server busy and disconnect
  await page.getByRole("button", { name: "Control", exact: true }).click();
  controlWs!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();

  // Server sends busy -> transitions to Busy state
  received.length = 0;
  await streamWs!.close();
  await expect(page.getByText("Read-only", { exact: true })).toBeVisible();
  await expect.poll(() => received.some((m) => m.type === "release")).toBe(true);
  await expect(page.getByRole("button", { name: "Control", exact: true })).toBeDisabled();
  controlWs!.send(JSON.stringify({ type: "control", state: "busy" }));
  await expect(page.getByText("Busy (another controller active)", { exact: true })).toBeVisible();

  // Control socket disconnects -> returns to Read-only without replaying input
  received.length = 0;
  await controlWs!.close();
  await expect(page.getByText("Read-only", { exact: true })).toBeVisible();
  expect(received).toHaveLength(0);
});

test("remote desktop clipboard ack-before-paste, echo suppression, and permission fallback", async ({ page }) => {
  await page.addInitScript(() => {
    const listeners: Record<string, ((event: { data: string }) => void)[]> = {};
    const emit = (event: { type: string; [key: string]: unknown }) => {
      for (const listener of listeners[event.type] ?? []) listener({ data: JSON.stringify(event) });
    };
    let allowClipboardRead = true;
    let localClip = "本機剪貼簿文字";
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        readText: () => (allowClipboardRead ? Promise.resolve(localClip) : Promise.reject(new Error("NotAllowedError"))),
        writeText: (val: string) => {
          localClip = val;
          return Promise.resolve();
        },
      },
    });
    Object.assign(window, {
      __setClipboardReadAllowed: (ok: boolean) => {
        allowClipboardRead = ok;
      },
      __getLocalClipboard: () => localClip,
      EventSource: class {
        onopen: (() => void) | null = null;
        constructor() {
          setTimeout(() => {
            this.onopen?.();
            emit({
              type: "machines",
              data: [{ id: "self", name: "Computer", dnsName: "self", os: "windows", state: "online", self: true, version: "test", protocol: 2 }],
            });
            emit({
              type: "snapshot",
              machine: "self",
              data: {
                nodes: [
                  { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } },
                  { id: "view", type: "screen-view", title: "Screen view", fields: {}, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 340, y: 0 } },
                ],
                states: {
                  computer: {
                    outputs: { screen: { type: "screen", value: { machine: "self", supported: true, remoteDesktop: 1 } } },
                    status: { state: "ok" },
                  },
                },
              },
            });
          }, 0);
        }
        addEventListener(type: string, listener: (event: { data: string }) => void) {
          (listeners[type] ??= []).push(listener);
        }
        close() {}
      },
    });
  });

  await page.route("**/api/v1/local/screen/settings", async (route) => {
    await route.fulfill({ json: { allowScreenView: true, allowScreenControl: true, allowClipboard: true } });
  });

  const { control: controlWs, received } = await openRemoteDesktop(page, { width: 1920, height: 1080, jpeg: await makeJpeg(page, 16, 9) });

  await page.getByRole("button", { name: "Control", exact: true }).click();
  controlWs!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();

  // Enable clipboard sharing
  await page.getByRole("button", { name: "Share clipboard", exact: true }).click();
  await expect.poll(() => received.some((m) => m.type === "clipboard-enable" && m.enabled === true)).toBe(true);
  expect(received.some((m) => m.type === "clipboard-set")).toBe(false);

  // Remote clipboard update writes to local clipboard and is not echoed back
  controlWs!.send(JSON.stringify({ type: "clipboard", text: "遠端複製內容", revision: 7 }));
  await expect.poll(() => page.evaluate(() => (window as unknown as { __getLocalClipboard: () => string }).__getLocalClipboard())).toBe("遠端複製內容");
  expect(received.some((m) => m.type === "clipboard-set")).toBe(false);

  // Ctrl+V with allowed clipboard read -> sends clipboard-set and waits for ack before sending Ctrl+V
  await page.evaluate(() => {
    void navigator.clipboard.writeText("新貼上內容");
  });
  await page.locator(".screen-ime-input").focus();
  await page.keyboard.press("Control+KeyV");
  await expect.poll(() => received.some((m) => m.type === "clipboard-set" && m.text === "新貼上內容")).toBe(true);
  const setMsg = received.find((m) => m.type === "clipboard-set" && m.text === "新貼上內容")!;
  expect(received.some((m) => m.type === "key" && m.code === "KeyV")).toBe(false);

  // Acknowledge clipboard-set -> now client sends KeyV paste sequence
  controlWs!.send(JSON.stringify({ type: "ack", id: setMsg.id }));
  await expect.poll(() => received.some((m) => m.type === "key" && m.code === "KeyV" && m.down === true)).toBe(true);
  await expect.poll(() => received.some((m) => m.type === "key" && m.code === "KeyV" && m.down === false)).toBe(true);

  // Simulate browser clipboard read rejection -> opens manual clipboard fallback without overwriting remote clipboard
  const countBeforeDeny = received.filter((m) => m.type === "clipboard-set").length;
  await page.evaluate(() => (window as unknown as { __setClipboardReadAllowed: (ok: boolean) => void }).__setClipboardReadAllowed(false));
  await page.locator(".screen-ime-input").focus();
  await page.keyboard.press("Control+KeyV");
  const manualBox = page.getByRole("textbox", { name: "Clipboard text", exact: true });
  await expect(manualBox).toBeVisible();
  expect(received.filter((m) => m.type === "clipboard-set")).toHaveLength(countBeforeDeny);

  // Manual fallback Read remote (clipboard-get) and Paste (Ctrl+V) with ack-before-paste
  await page.getByRole("button", { name: "Read remote", exact: true }).click();
  await expect.poll(() => received.some((m) => m.type === "clipboard-get")).toBe(true);
  await manualBox.fill("手動貼上測試");
  await page.getByRole("button", { name: "Paste (Ctrl+V)", exact: true }).click();
  await expect.poll(() => received.some((m) => m.type === "clipboard-set" && m.text === "手動貼上測試")).toBe(true);
  const manualSet = received.find((m) => m.type === "clipboard-set" && m.text === "手動貼上測試")!;
  controlWs!.send(JSON.stringify({ type: "ack", id: manualSet.id }));
  await expect
    .poll(() => received.filter((m) => m.type === "key" && m.code === "KeyV" && m.down === true).length)
    .toBe(2);

  // A clipboard read from an old lease must not paste after release and reacquire.
  await page.evaluate(() => {
    Object.defineProperty(navigator.clipboard, "readText", {
      configurable: true,
      value: () => new Promise<string>((resolve) => {
        Object.assign(window, { __resolveOldClipboard: resolve });
      }),
    });
  });
  await page.locator(".screen-ime-input").focus();
  await page.keyboard.press("Control+KeyV");
  await expect.poll(() => page.evaluate(() => typeof (window as unknown as { __resolveOldClipboard?: unknown }).__resolveOldClipboard)).toBe("function");
  await page.evaluate(() => window.dispatchEvent(new Event("blur")));
  await expect(page.getByText("Read-only", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Control", exact: true }).click();
  controlWs!.send(JSON.stringify({ type: "control", state: "granted" }));
  await expect(page.getByText("Controlling", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Share clipboard", exact: true }).click();
  const setsBeforeOldRead = received.filter((m) => m.type === "clipboard-set").length;
  await page.evaluate(async () => {
    (window as unknown as { __resolveOldClipboard: (text: string) => void }).__resolveOldClipboard("過期的剪貼簿內容");
    await Promise.resolve();
  });
  expect(received.filter((m) => m.type === "clipboard-set")).toHaveLength(setsBeforeOldRead);
  await page.routeWebSocket("**/screen/video/ws?*",(ws)=>{
    ws.send(JSON.stringify({type:"video_error",message:"NVIDIA 驅動版本不支援內附編碼器"}));
  });
  await page.getByRole("checkbox",{name:"Low latency",exact:true}).uncheck();
  await page.getByRole("button",{name:"Apply GPU video"}).click();
  await expect(page.getByRole("alert")).toHaveText("NVIDIA 驅動版本不支援內附編碼器");
});

test("monitor selector reconnects the stream, retargets control and is remembered", async ({ page }) => {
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
            emit({
              type: "snapshot",
              machine: "self",
              data: {
                nodes: [
                  { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } },
                  { id: "view", type: "screen-view", title: "Screen view", fields: {}, inputs: { screen: [{ machine: "self", node: "computer", port: "screen" }] }, position: { x: 340, y: 0 } },
                ],
                states: { computer: { outputs: { screen: { type: "screen", value: { machine: "self", supported: true, remoteDesktop: 1 } } }, status: { state: "ok" } } },
              },
            });
          }, 0);
        }
        addEventListener(type: string, listener: (event: { data: string }) => void) {
          (listeners[type] ??= []).push(listener);
        }
        close() {}
      },
    });
  });
  await page.route("**/api/v1/local/screen/settings", (route) => route.fulfill({ json: { allowScreenView: true, allowScreenControl: true, allowClipboard: false } }));
  const streamUrls: string[] = [];
  const controls: { ws: WebSocketRoute; received: Record<string, unknown>[] }[] = [];
  await page.routeWebSocket("**/api/v1/m/self/screen/stream/ws**", (ws) => {
    streamUrls.push(ws.url());
    ws.send(JSON.stringify({ type: "hello", version: 1 }));
  });
  await page.routeWebSocket("**/api/v1/m/self/screen/control/ws", (ws) => {
    const entry = { ws, received: [] as Record<string, unknown>[] };
    controls.push(entry);
    ws.onMessage((msg) => typeof msg === "string" && entry.received.push(JSON.parse(msg) as Record<string, unknown>));
    ws.send(JSON.stringify({
      type: "hello", version: 1, controlAllowed: true, clipboardAllowed: false,
      displays: [
        { index: 0, name: "A", x: 0, y: 0, width: 1920, height: 1080, primary: true },
        { index: 1, name: "B", x: -1280, y: 0, width: 1280, height: 720, primary: false },
      ],
    }));
  });

  await page.goto("/");
  const selector = page.getByRole("combobox", { name: "Monitor" });
  await expect(selector).toBeVisible();
  await expect(selector.locator("option")).toHaveText(["1: 1920×1080 (primary)", "2: 1280×720"]);
  expect(streamUrls[0]).not.toContain("display=");

  await selector.selectOption("1");
  await expect.poll(() => streamUrls.some((u) => u.includes("display=1"))).toBe(true);
  await expect.poll(() => controls.length).toBeGreaterThan(1);
  await expect.poll(() => controls.at(-1)!.received.some((m) => m.type === "display" && m.index === 1)).toBe(true);
  expect(await page.evaluate(() => localStorage.getItem("agenttree.screen.display.self"))).toBe("1");

  // The choice survives a reload.
  const before = streamUrls.length;
  await page.reload();
  await expect.poll(() => streamUrls.slice(before).some((u) => u.includes("display=1"))).toBe(true);
  await expect(page.getByRole("combobox", { name: "Monitor" })).toHaveValue("1");
});
