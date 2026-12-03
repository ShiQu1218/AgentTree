import { describe, expect, test, vi } from "vitest";
import {
  chordMessages,
  computeCursorOverlayRect,
  computeRenderedImageRect,
  createFrameDecoderQueue,
  CursorShapeStore,
  cursorCss,
  isAllowedKeyCode,
  isPointerButton,
  remoteButton,
  loadDisplayChoice,
  mapPointerToFrame,
  MAX_CLIPBOARD_TEXT_BYTES,
  MAX_CURSOR_SHAPES,
  MAX_INPUT_TEXT_BYTES,
  normalizeWheelDelta,
  parseControlMessage,
  parseDisplays,
  parseStreamMessage,
  RemoteInputSession,
  SPECIAL_KEY_CHORDS,
  resolveDisplay,
  saveDisplayChoice,
  validateClipboardText,
  validateTextInput,
  type DecodedFrame,
} from "./screen";

describe("coordinate mapping and letterboxing", () => {
  test("computes active image box with pillarbox/letterbox offsets in fit mode", () => {
    // 1920x1080 (16:9) inside 480x300 (16:10) -> width=480, height=270, top offset=15
    const rect = computeRenderedImageRect(
      { left: 100, top: 50, width: 480, height: 300 },
      { width: 1920, height: 1080 },
      "fit",
    );
    expect(rect).toEqual({ left: 100, top: 65, width: 480, height: 270 });

    // Rejects black bar click at top (y=55 < 65) and bottom (y=340 > 335)
    expect(
      mapPointerToFrame(200, 55, { left: 100, top: 50, width: 480, height: 300 }, { width: 1920, height: 1080 }),
    ).toBeNull();
    expect(
      mapPointerToFrame(200, 340, { left: 100, top: 50, width: 480, height: 300 }, { width: 1920, height: 1080 }),
    ).toBeNull();

    // Maps center of active image to (0.5, 0.5)
    expect(
      mapPointerToFrame(340, 200, { left: 100, top: 50, width: 480, height: 300 }, { width: 1920, height: 1080 }),
    ).toEqual({ x: 0.5, y: 0.5, width: 1920, height: 1080 });
  });

  test("clamps out-of-bounds coordinates during pointer capture drag and pointerup", () => {
    const container = { left: 100, top: 50, width: 480, height: 300 };
    const frame = { width: 1920, height: 1080 };
    expect(mapPointerToFrame(20, 10, container, frame, { clamp: true })).toEqual({
      x: 0,
      y: 0,
      width: 1920,
      height: 1080,
    });
    expect(mapPointerToFrame(900, 500, container, frame, { clamp: true })).toEqual({
      x: 1,
      y: 1,
      width: 1920,
      height: 1080,
    });
  });

  test("maps 1:1 coordinates in original size mode", () => {
    const container = { left: 10, top: 20, width: 1920, height: 1080 };
    const frame = { width: 1920, height: 1080 };
    expect(mapPointerToFrame(970, 560, container, frame, { mode: "original" })).toEqual({
      x: 0.5,
      y: 0.5,
      width: 1920,
      height: 1080,
    });
  });
});

describe("wheel normalization", () => {
  test("normalizes pixel, line, and page wheel deltas and rejects zero or non-finite values", () => {
    expect(normalizeWheelDelta({ deltaX: 0, deltaY: -120, deltaMode: 0 })).toEqual({ dx: 0, dy: -120 });
    expect(normalizeWheelDelta({ deltaX: 2, deltaY: -3, deltaMode: 1 })).toEqual({ dx: 80, dy: -120 });
    expect(normalizeWheelDelta({ deltaX: 0, deltaY: 1, deltaMode: 2 })).toEqual({ dx: 0, dy: 800 });
    expect(normalizeWheelDelta({ deltaX: 0, deltaY: -0, deltaMode: 0 })).toBeNull();
    expect(normalizeWheelDelta({ deltaX: Number.NaN, deltaY: 10 })).toBeNull();
    expect(normalizeWheelDelta({ deltaX: 99999, deltaY: -99999 })).toEqual({ dx: 4096, dy: -4096 });
  });
});

describe("keyboard whitelist and text/clipboard validation", () => {
  test("accepts standard KeyboardEvent.code whitelist and rejects unknown codes", () => {
    expect(isAllowedKeyCode("KeyA")).toBe(true);
    expect(isAllowedKeyCode("ShiftLeft")).toBe(true);
    expect(isAllowedKeyCode("ShiftRight")).toBe(true);
    expect(isAllowedKeyCode("ControlLeft")).toBe(true);
    expect(isAllowedKeyCode("ControlRight")).toBe(true);
    expect(isAllowedKeyCode("AltLeft")).toBe(true);
    expect(isAllowedKeyCode("AltRight")).toBe(true);
    expect(isAllowedKeyCode("ArrowDown")).toBe(true);
    expect(isAllowedKeyCode("NumpadEnter")).toBe(true);
    expect(isAllowedKeyCode("Unidentified")).toBe(false);
    expect(isAllowedKeyCode("Power")).toBe(false);
    expect(isAllowedKeyCode("")).toBe(false);
  });

  test("validates IME text and clipboard strings including CJK, emoji surrogate pairs, and byte limits", () => {
    expect(validateTextInput("臺灣繁體中文😀\n第二行")).toEqual({ ok: true, text: "臺灣繁體中文😀\n第二行" });
    expect(validateTextInput("")).toEqual({ ok: false, reason: "empty" });
    expect(validateTextInput("bad\0nul")).toEqual({ ok: false, reason: "nul" });
    expect(validateTextInput("\ud800")).toEqual({ ok: false, reason: "invalid_utf8" });
    expect(validateTextInput("a".repeat(MAX_INPUT_TEXT_BYTES + 1))).toEqual({ ok: false, reason: "too_large" });

    // Clipboard allows empty string and up to 64 KiB UTF-8
    expect(validateClipboardText("")).toEqual({ ok: true, text: "" });
    expect(validateClipboardText("行一\r\n行二🎉")).toEqual({ ok: true, text: "行一\r\n行二🎉" });
    expect(validateClipboardText("a".repeat(MAX_CLIPBOARD_TEXT_BYTES))).toEqual({
      ok: true,
      text: "a".repeat(MAX_CLIPBOARD_TEXT_BYTES),
    });
    expect(validateClipboardText("a".repeat(MAX_CLIPBOARD_TEXT_BYTES + 1))).toEqual({
      ok: false,
      reason: "too_large",
    });
  });
});

describe("stream frame pairing and bounded decode queue", () => {
  test("pairs frame metadata with JPEG binary, bounds concurrent decodes to 1+1, and revokes old URLs", async () => {
    const ready: DecodedFrame[] = [];
    const unsupported: number[] = [];
    const created: string[] = [];
    const revoked: string[] = [];
    const resolvers: (() => void)[] = [];
    let seq = 0;

    const queue = createFrameDecoderQueue({
      onFrameReady: (frame) => ready.push(frame),
      onUnsupportedVersion: (v) => unsupported.push(v),
      createObjectURL: () => {
        const url = `blob:test-${++seq}`;
        created.push(url);
        return url;
      },
      revokeObjectURL: (url) => revoked.push(url),
      decodeImage: () => new Promise<void>((resolve) => resolvers.push(resolve)),
    });

    // Binary before hello is ignored
    queue.handleBinary(new Blob([new Uint8Array([1, 2])]));
    expect(created).toHaveLength(0);

    queue.handleText(JSON.stringify({ type: "hello", version: 1 }));

    // Frame 1 starts decoding immediately
    queue.handleText(JSON.stringify({ type: "frame", width: 1920, height: 1080 }));
    queue.handleBinary(new Blob([new Uint8Array([1])]));
    expect(created).toEqual(["blob:test-1"]);
    expect(ready).toHaveLength(0);

    // Frame 2 and Frame 3 arrive while Frame 1 is still decoding -> Frame 2 is dropped, only Frame 3 is queued
    queue.handleText(JSON.stringify({ type: "frame", width: 1920, height: 1080 }));
    queue.handleBinary(new Blob([new Uint8Array([2])]));
    queue.handleText(JSON.stringify({ type: "frame", width: 2560, height: 1440 }));
    queue.handleBinary(new Blob([new Uint8Array([3])]));
    expect(created).toEqual(["blob:test-1"]);

    // Resolve Frame 1 decode
    resolvers.shift()!();
    await Promise.resolve();
    await Promise.resolve();
    expect(ready).toEqual([{ url: "blob:test-1", width: 1920, height: 1080, sizeChanged: false }]);
    expect(created).toEqual(["blob:test-1", "blob:test-2"]);

    // Resolve Frame 3 decode (which replaced Frame 2)
    resolvers.shift()!();
    await Promise.resolve();
    await Promise.resolve();
    expect(ready).toHaveLength(2);
    expect(ready[1]).toEqual({ url: "blob:test-2", width: 2560, height: 1440, sizeChanged: true });
    expect(revoked).toEqual(["blob:test-1"]);

    queue.dispose();
    expect(revoked).toEqual(["blob:test-1", "blob:test-2"]);
    expect(unsupported).toEqual([]);
  });

  test("reports unsupported stream protocol version", () => {
    const unsupported: number[] = [];
    const queue = createFrameDecoderQueue({
      onFrameReady: () => {},
      onUnsupportedVersion: (v) => unsupported.push(v),
    });
    queue.handleText(JSON.stringify({ type: "hello", version: 99 }));
    expect(unsupported).toEqual([99]);
  });
});

describe("RemoteInputSession control, stuck-key prevention, and clipboard ack-before-paste", () => {
  test("flushes initial click on granted without dropping or duplicating, and releases held keys on blur", () => {
    const session = new RemoteInputSession();
    session.startPendingClick(0, { x: 0.25, y: 0.75, width: 1920, height: 1080 });
    session.finishPendingClickUp(0, { x: 0.25, y: 0.75, width: 1920, height: 1080 });

    const flushed = session.flushPendingClick({ width: 1920, height: 1080 });
    expect(flushed).toEqual([
      { type: "pointer", kind: "down", x: 0.25, y: 0.75, button: 0, width: 1920, height: 1080 },
      { type: "pointer", kind: "up", x: 0.25, y: 0.75, button: 0, width: 1920, height: 1080 },
    ]);
    // Second flush is empty (no duplicate injection)
    expect(session.flushPendingClick({ width: 1920, height: 1080 })).toEqual([]);

    // Hold keys and buttons, then drain on blur/revoke (using updated frame size if resized)
    session.recordKeyDown("ShiftLeft");
    session.recordKeyDown("KeyA");
    session.recordPointerDown(2, { x: 0.5, y: 0.5, width: 1920, height: 1080 });

    const released = session.drainHeldInputs({ width: 2560, height: 1440 });
    expect(released).toEqual([
      { type: "pointer", kind: "up", x: 0.5, y: 0.5, button: 2, width: 2560, height: 1440 },
      { type: "key", code: "ShiftLeft", down: false },
      { type: "key", code: "KeyA", down: false },
    ]);
    expect(session.heldKeys.size).toBe(0);
    expect(session.heldButtons.size).toBe(0);
  });

  test("enforces clipboard echo suppression, A->B->A round-trip, and ack-before-paste", () => {
    const session = new RemoteInputSession();
    expect(session.acceptRemoteClipboard("hello", 1)).toBe(true);
    // Same revision or same content is suppressed
    expect(session.acceptRemoteClipboard("other", 1)).toBe(false);
    expect(session.acceptRemoteClipboard("hello", 2)).toBe(false);
    // An explicit write cannot rely on cached remote clipboard content.
    expect(session.prepareClipboardSet("hello")?.message).toMatchObject({ type: "clipboard-set", text: "hello" });

    // Paste prepares clipboard-set and waits for matching ack before sending Ctrl+V
    const pasteReq = session.prepareClipboardSet("貼上測試", { pasteAfterAck: true });
    expect(pasteReq).toEqual({
      id: "cb-2",
      message: { type: "clipboard-set", text: "貼上測試", id: "cb-2" },
    });
    // Remote subsequently copying "hello" again (A -> B -> A) must be accepted
    expect(session.acceptRemoteClipboard("hello", 3)).toBe(true);
    expect(session.consumeClipboardAck("wrong-id")).toEqual([]);
    expect(session.consumeClipboardAck("cb-2")).toEqual([
      { type: "key", code: "ControlLeft", down: true },
      { type: "key", code: "KeyV", down: true },
      { type: "key", code: "KeyV", down: false },
      { type: "key", code: "ControlLeft", down: false },
    ]);
    // Consuming the same ack again is a no-op
    expect(session.consumeClipboardAck("cb-2")).toEqual([]);
    const cancelled = session.prepareClipboardSet("取消貼上", { pasteAfterAck: true })!;
    session.cancelPendingPaste();
    expect(session.consumeClipboardAck(cancelled.id)).toEqual([]);
  });

  test("parses server control and stream messages strictly", () => {
    expect(parseStreamMessage('{"type":"hello","version":1}')).toEqual({ type: "hello", version: 1 });
    expect(parseStreamMessage('{"type":"frame","width":1920,"height":1080}')).toEqual({
      type: "frame",
      width: 1920,
      height: 1080,
    });
    expect(parseStreamMessage('{"type":"frame","width":0,"height":1080}')).toBeNull();

    expect(
      parseControlMessage('{"type":"hello","version":1,"controlAllowed":true,"clipboardAllowed":false}'),
    ).toEqual({
      type: "hello",
      version: 1,
      controlAllowed: true,
      clipboardAllowed: false,
      displays: [],
    });
    expect(parseControlMessage('{"type":"control","state":"granted"}')).toEqual({
      type: "control",
      state: "granted",
    });
    expect(parseControlMessage('{"type":"clipboard","text":"abc","revision":3}')).toEqual({
      type: "clipboard",
      text: "abc",
      revision: 3,
    });
    expect(parseControlMessage('{"type":"ack","id":"cb-1"}')).toEqual({ type: "ack", id: "cb-1" });
  });
});

describe("pointer buttons and special key chords", () => {
  test("accepts buttons 0 to 4 and rejects others", () => {
    for (const b of [0, 1, 2, 3, 4]) expect(isPointerButton(b)).toBe(true);
    for (const b of [-1, 5, 1.5, "3", null]) expect(isPointerButton(b)).toBe(false);
  });

  test("tracks back/forward buttons as held and releases them", () => {
    const session = new RemoteInputSession();
    const coords = { x: 0.5, y: 0.5, width: 1920, height: 1080 };
    session.recordPointerDown(3, coords);
    session.recordPointerDown(4, coords);
    const released = session.drainHeldInputs({ width: 1920, height: 1080 });
    expect(released.map((m) => (m as { button: number }).button)).toEqual([3, 4]);
    expect(session.heldButtons.size).toBe(0);
  });

  test("chord presses keys in order and releases them in reverse", () => {
    expect(chordMessages(["AltLeft", "Tab"])).toEqual([
      { type: "key", code: "AltLeft", down: true },
      { type: "key", code: "Tab", down: true },
      { type: "key", code: "Tab", down: false },
      { type: "key", code: "AltLeft", down: false },
    ]);
  });

  test("every special chord uses whitelisted key codes", () => {
    for (const chord of SPECIAL_KEY_CHORDS) {
      for (const code of chord.codes) expect(isAllowedKeyCode(code)).toBe(true);
    }
  });
});

describe("remote cursor messages", () => {
  // Smallest valid PNG header bytes; the validator only checks the signature, the browser decodes the rest.
  const png = btoa("\x89PNG\r\n\x1a\n" + "payload");
  const shape = { type: "cursor-shape", id: 3, png, hotX: 1, hotY: 2, width: 32, height: 32 };
  const parse = (v: unknown) => parseControlMessage(JSON.stringify(v));

  test("accepts a well-formed shape and position", () => {
    expect(parse(shape)).toEqual(shape);
    expect(parse({ type: "cursor", id: 3, x: 0.25, y: 1, visible: true })).toEqual({
      type: "cursor",
      id: 3,
      x: 0.25,
      y: 1,
      visible: true,
    });
    expect(parse({ type: "cursor", id: 0, x: 0, y: 0, visible: false })).not.toBeNull();
  });

  test("rejects bad base64, non-PNG data, and oversized or inconsistent shapes", () => {
    expect(parse({ ...shape, png: "not base64!" })).toBeNull();
    expect(parse({ ...shape, png: "abc" })).toBeNull();
    expect(parse({ ...shape, png: btoa("GIF89a-not-a-png") })).toBeNull();
    expect(parse({ ...shape, png: "" })).toBeNull();
    expect(parse({ ...shape, png: "A".repeat(200 * 1024) })).toBeNull();
    expect(parse({ ...shape, width: 257 })).toBeNull();
    expect(parse({ ...shape, height: 0 })).toBeNull();
    expect(parse({ ...shape, hotX: 32 })).toBeNull();
    expect(parse({ ...shape, hotY: -1 })).toBeNull();
    expect(parse({ ...shape, hotX: 1.5 })).toBeNull();
    expect(parse({ ...shape, id: 0 })).toBeNull();
    expect(parse({ ...shape, id: "3" })).toBeNull();
  });

  test("rejects out-of-range or mistyped positions", () => {
    expect(parse({ type: "cursor", id: 1, x: 1.1, y: 0, visible: true })).toBeNull();
    expect(parse({ type: "cursor", id: 1, x: 0, y: -0.1, visible: true })).toBeNull();
    expect(parse({ type: "cursor", id: 1, x: "0", y: 0, visible: true })).toBeNull();
    expect(parse({ type: "cursor", id: 1, x: 0, y: 0, visible: 1 })).toBeNull();
    expect(parse({ type: "cursor", id: -1, x: 0, y: 0, visible: true })).toBeNull();
    expect(parse({ type: "cursor", id: 1, x: null, y: 0, visible: true })).toBeNull();
  });

  test("builds a CSS cursor with the hotspot and a fallback", () => {
    expect(cursorCss(shape)).toBe(`url(data:image/png;base64,${png}) 1 2, default`);
  });

  test("shape store keeps a bounded number of shapes, dropping the oldest", () => {
    const store = new CursorShapeStore();
    for (let id = 1; id <= MAX_CURSOR_SHAPES + 1; id++) store.add({ ...shape, id });
    expect(store.get(1)).toBeUndefined();
    expect(store.get(2)).toBeDefined();
    expect(store.get(MAX_CURSOR_SHAPES + 1)).toBeDefined();
    store.clear();
    expect(store.get(2)).toBeUndefined();
  });
});

describe("remote cursor overlay placement", () => {
  const shape = { hotX: 4, hotY: 6, width: 32, height: 32 };

  test("maps the hotspot through the rendered image rect, offset by the hotspot", () => {
    // 1920x1080 frame drawn at half size inside the overlay's coordinate space.
    const rendered = { left: 10, top: 20, width: 960, height: 540 };
    const rect = computeCursorOverlayRect(rendered, { width: 1920, height: 1080 }, { x: 0.5, y: 0.5 }, shape);
    expect(rect).toEqual({ left: 10 + 480 - 2, top: 20 + 270 - 3, width: 16, height: 16 });
  });

  test("a letterboxed image rect places the cursor inside the active area only", () => {
    const rendered = computeRenderedImageRect({ left: 0, top: 0, width: 480, height: 300 }, { width: 1920, height: 1080 }, "fit")!;
    const rect = computeCursorOverlayRect(rendered, { width: 1920, height: 1080 }, { x: 0, y: 0 }, { hotX: 0, hotY: 0, width: 8, height: 8 })!;
    expect(rect.left).toBe(0);
    expect(rect.top).toBe(15);
    expect(rect.width).toBe(2);
  });

  test("original size keeps the cursor at native size", () => {
    const rendered = { left: 0, top: 0, width: 1920, height: 1080 };
    const rect = computeCursorOverlayRect(rendered, { width: 1920, height: 1080 }, { x: 1, y: 1 }, shape)!;
    expect(rect).toEqual({ left: 1916, top: 1074, width: 32, height: 32 });
  });

  test("returns null for an unusable rendered rect or position", () => {
    expect(computeCursorOverlayRect({ left: 0, top: 0, width: 0, height: 10 }, { width: 10, height: 10 }, { x: 0, y: 0 }, shape)).toBeNull();
    expect(computeCursorOverlayRect({ left: 0, top: 0, width: 10, height: 10 }, { width: 0, height: 10 }, { x: 0, y: 0 }, shape)).toBeNull();
    expect(computeCursorOverlayRect({ left: 0, top: 0, width: 10, height: 10 }, { width: 10, height: 10 }, { x: NaN, y: 0 }, shape)).toBeNull();
  });
});

describe("display selection", () => {
  const display = (index: number, extra: Record<string, unknown> = {}) => ({
    index, name: `\\.\DISPLAY${index + 1}`, x: index * 1920, y: 0, width: 1920, height: 1080, primary: index === 0, ...extra,
  });

  test("hello carries a validated display list and older hosts yield an empty list", () => {
    const hello = (extra: object) => JSON.stringify({ type: "hello", version: 1, controlAllowed: true, clipboardAllowed: false, ...extra });
    expect(parseControlMessage(hello({ displays: [display(0), display(1)] }))).toMatchObject({ displays: [display(0), display(1)] });
    expect(parseControlMessage(hello({}))).toMatchObject({ displays: [] });
  });

  test("rejects the whole list when any entry is malformed or out of order", () => {
    for (const displays of [
      [display(1)],
      [display(0), display(2)],
      [display(0, { width: 0 })],
      [display(0, { width: 1.5 })],
      [display(0, { primary: "yes" })],
      [display(0, { name: 5 })],
      [display(0), null],
      "displays",
      { 0: display(0) },
    ]) {
      expect(parseDisplays(displays)).toEqual([]);
    }
    expect(parseDisplays(Array.from({ length: 17 }, (_, i) => display(i)))).toEqual([]);
  });

  test("keeps negative origins and falls back to the primary for a vanished monitor", () => {
    const list = parseDisplays([display(0), display(1, { x: -1920 })]);
    expect(list[1].x).toBe(-1920);
    expect(resolveDisplay(list, 1)).toBe(1);
    expect(resolveDisplay(list, 4)).toBe(0);
    expect(resolveDisplay([], 1)).toBe(0);
  });

  test("remembers the choice per machine and survives unavailable storage", () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) });
    expect(loadDisplayChoice("alpha")).toBe(0);
    saveDisplayChoice("alpha", 2);
    expect(loadDisplayChoice("alpha")).toBe(2);
    expect(loadDisplayChoice("beta")).toBe(0);
    store.set("agenttree.screen.display.beta", "-3");
    expect(loadDisplayChoice("beta")).toBe(0);
    store.set("agenttree.screen.display.beta", "junk");
    expect(loadDisplayChoice("beta")).toBe(0);
    vi.stubGlobal("localStorage", { getItem: () => { throw new Error("blocked"); }, setItem: () => { throw new Error("blocked"); } });
    expect(loadDisplayChoice("alpha")).toBe(0);
    expect(() => saveDisplayChoice("alpha", 1)).not.toThrow();
    vi.unstubAllGlobals();
  });
});

describe("remoteButton", () => {
  test("a touch is a left click unless the right-click toggle is on", () => {
    expect(remoteButton({ pointerType: "touch", button: 0 }, false)).toBe(0);
    expect(remoteButton({ pointerType: "touch", button: 0 }, true)).toBe(2);
  });

  test("a mouse or pen keeps its own button", () => {
    expect(remoteButton({ pointerType: "mouse", button: 0 }, true)).toBe(0);
    expect(remoteButton({ pointerType: "mouse", button: 2 }, false)).toBe(2);
    expect(remoteButton({ pointerType: "pen", button: 0 }, true)).toBe(0);
  });
});
