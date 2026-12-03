// Pure helpers and state coordinators for the Remote Desktop (ScreenFace) wire contract.

export const PROTOCOL_VERSION = 1;
export const MAX_CONTROL_JSON_BYTES = 256 * 1024;
export const MAX_CLIPBOARD_TEXT_BYTES = 64 * 1024;
export const MAX_INPUT_TEXT_BYTES = 8 * 1024;
export const HEARTBEAT_INTERVAL_MS = 1000;
export const MAX_WHEEL_DELTA = 4096;
export const MAX_SCREEN_DIMENSION = 32767;
export const MAX_CURSOR_EDGE = 256;
export const MAX_CURSOR_PNG_BYTES = 128 * 1024;
export const MAX_CURSOR_SHAPES = 256;

export type ScaleMode = "fit" | "original";
export type ControlState = "readonly" | "acquiring" | "granted" | "busy";
// 0 left, 1 middle, 2 right, 3 browser back (XBUTTON1), 4 browser forward (XBUTTON2).
export type PointerButton = 0 | 1 | 2 | 3 | 4;

export interface FrameSize {
  width: number;
  height: number;
}

export interface RectLike {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface DisplayInfo {
  index: number;
  name: string;
  x: number;
  y: number;
  width: number;
  height: number;
  primary: boolean;
}

export type ControlClientMessage =
  | { type: "acquire" }
  | { type: "display"; index: number }
  | { type: "release" }
  | { type: "heartbeat" }
  | { type: "pointer"; kind: "move"; x: number; y: number; width: number; height: number }
  | { type: "pointer"; kind: "down" | "up"; x: number; y: number; button: PointerButton; width: number; height: number }
  | { type: "wheel"; dx: number; dy: number; x: number; y: number; width: number; height: number }
  | { type: "key"; code: string; down: boolean }
  | { type: "text"; text: string }
  | { type: "clipboard-enable"; enabled: boolean }
  | { type: "clipboard-get" }
  | { type: "clipboard-set"; text: string; id: string };

export type StreamServerMessage =
  | { type: "hello"; version: number }
  | { type: "frame"; width: number; height: number }
  | { type: "error"; code: string; message: string };

export interface CursorShape {
  id: number;
  png: string;
  hotX: number;
  hotY: number;
  width: number;
  height: number;
}

export type ControlServerMessage =
  | { type: "hello"; version: number; controlAllowed: boolean; clipboardAllowed: boolean; displays: DisplayInfo[] }
  | ({ type: "cursor-shape" } & CursorShape)
  | { type: "cursor"; id: number; x: number; y: number; visible: boolean }
  | { type: "control"; state: "granted" | "busy" | "released" }
  | { type: "clipboard"; text: string; revision?: number }
  | { type: "ack"; id: string }
  | { type: "error"; code: string; message: string };

export const ALLOWED_KEY_CODES: ReadonlySet<string> = new Set([
  // Letters
  "KeyA", "KeyB", "KeyC", "KeyD", "KeyE", "KeyF", "KeyG", "KeyH", "KeyI", "KeyJ",
  "KeyK", "KeyL", "KeyM", "KeyN", "KeyO", "KeyP", "KeyQ", "KeyR", "KeyS", "KeyT",
  "KeyU", "KeyV", "KeyW", "KeyX", "KeyY", "KeyZ",
  // Digits
  "Digit0", "Digit1", "Digit2", "Digit3", "Digit4",
  "Digit5", "Digit6", "Digit7", "Digit8", "Digit9",
  // Function keys
  "F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12",
  "F13", "F14", "F15", "F16", "F17", "F18", "F19", "F20", "F21", "F22", "F23", "F24",
  // Modifiers (left and right)
  "ShiftLeft", "ShiftRight",
  "ControlLeft", "ControlRight",
  "AltLeft", "AltRight",
  "MetaLeft", "MetaRight",
  // Navigation, editing, and extended keys
  "Escape", "Tab", "CapsLock", "Space", "Enter", "Backspace",
  "Insert", "Delete", "Home", "End", "PageUp", "PageDown",
  "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
  "PrintScreen", "ScrollLock", "Pause", "ContextMenu",
  // Punctuation / OEM keys
  "Backquote", "Minus", "Equal", "BracketLeft", "BracketRight",
  "Backslash", "IntlBackslash", "Semicolon", "Quote", "Comma", "Period", "Slash",
  // Numpad
  "NumLock",
  "Numpad0", "Numpad1", "Numpad2", "Numpad3", "Numpad4",
  "Numpad5", "Numpad6", "Numpad7", "Numpad8", "Numpad9",
  "NumpadAdd", "NumpadSubtract", "NumpadMultiply", "NumpadDivide",
  "NumpadDecimal", "NumpadEnter",
]);

export function isAllowedKeyCode(code: unknown): code is string {
  return typeof code === "string" && ALLOWED_KEY_CODES.has(code);
}

/** The remote button a pointer presses: a touch is a right-click while the right-click toggle is on. */
export function remoteButton(e: { pointerType: string; button: number }, touchRight: boolean): number {
  return e.pointerType === "touch" && touchRight ? 2 : e.button;
}

export function isPointerButton(button: unknown): button is PointerButton {
  return button === 0 || button === 1 || button === 2 || button === 3 || button === 4;
}

export interface SpecialKeyChord {
  id: string;
  codes: readonly string[];
}

// Chords the browser cannot reliably deliver; Ctrl+Alt+Del and Win+L are not injectable via SendInput.
export const SPECIAL_KEY_CHORDS: readonly SpecialKeyChord[] = [
  { id: "win", codes: ["MetaLeft"] },
  { id: "altTab", codes: ["AltLeft", "Tab"] },
  { id: "ctrlEsc", codes: ["ControlLeft", "Escape"] },
  { id: "ctrlShiftEsc", codes: ["ControlLeft", "ShiftLeft", "Escape"] },
  { id: "altF4", codes: ["AltLeft", "F4"] },
  { id: "printScreen", codes: ["PrintScreen"] },
];

/** Key-down messages in order, then key-up messages in reverse order. */
export function chordMessages(codes: readonly string[]): ControlClientMessage[] {
  return [
    ...codes.map((code): ControlClientMessage => ({ type: "key", code, down: true })),
    ...[...codes].reverse().map((code): ControlClientMessage => ({ type: "key", code, down: false })),
  ];
}

function normalizeZero(n: number): number {
  return Object.is(n, -0) ? 0 : n;
}

function isPositiveFinite(n: unknown): n is number {
  return typeof n === "number" && Number.isFinite(n) && n > 0;
}

function isPositiveInt(n: unknown): n is number {
  return typeof n === "number" && Number.isInteger(n) && n > 0 && n <= MAX_SCREEN_DIMENSION;
}

/**
 * Computes the active displayed image rectangle inside a container or image element bounding box.
 * In "fit" mode, accounts for object-fit: contain letterboxing (黑邊).
 */
export function computeRenderedImageRect(
  container: RectLike,
  frame: FrameSize,
  mode: ScaleMode = "fit",
): RectLike | null {
  if (
    !Number.isFinite(container.left) ||
    !Number.isFinite(container.top) ||
    !isPositiveFinite(container.width) ||
    !isPositiveFinite(container.height) ||
    !isPositiveInt(frame.width) ||
    !isPositiveInt(frame.height)
  ) {
    return null;
  }
  if (mode === "original") {
    return {
      left: container.left,
      top: container.top,
      width: container.width,
      height: container.height,
    };
  }
  const scale = Math.min(container.width / frame.width, container.height / frame.height);
  if (!isPositiveFinite(scale)) return null;
  const width = frame.width * scale;
  const height = frame.height * scale;
  const left = container.left + (container.width - width) / 2;
  const top = container.top + (container.height - height) / 2;
  return { left, top, width, height };
}

/**
 * Maps client coordinates to normalized 0..1 coordinates within the active image area.
 * Returns null if the pointer is in the letterbox black bars (黑邊) or outside the image when clamp is false.
 */
export function mapPointerToFrame(
  clientX: number,
  clientY: number,
  container: RectLike,
  frame: FrameSize,
  options?: { mode?: ScaleMode; clamp?: boolean },
): { x: number; y: number; width: number; height: number } | null {
  if (!Number.isFinite(clientX) || !Number.isFinite(clientY)) return null;
  const rendered = computeRenderedImageRect(container, frame, options?.mode ?? "fit");
  if (!rendered) return null;

  const rawX = (clientX - rendered.left) / rendered.width;
  const rawY = (clientY - rendered.top) / rendered.height;
  const inside = rawX >= 0 && rawX <= 1 && rawY >= 0 && rawY <= 1;
  if (!inside && !options?.clamp) {
    return null;
  }
  const x = normalizeZero(Math.min(1, Math.max(0, rawX)));
  const y = normalizeZero(Math.min(1, Math.max(0, rawY)));
  return { x, y, width: frame.width, height: frame.height };
}

/**
 * Normalizes WheelEvent deltas into finite CSS pixel values.
 */
export function normalizeWheelDelta(event: {
  deltaX: number;
  deltaY: number;
  deltaMode?: number;
}): { dx: number; dy: number } | null {
  if (!Number.isFinite(event.deltaX) || !Number.isFinite(event.deltaY)) return null;
  const factor = event.deltaMode === 1 ? 40 : event.deltaMode === 2 ? 800 : 1;
  const dx = normalizeZero(Math.min(MAX_WHEEL_DELTA, Math.max(-MAX_WHEEL_DELTA, event.deltaX * factor)));
  const dy = normalizeZero(Math.min(MAX_WHEEL_DELTA, Math.max(-MAX_WHEEL_DELTA, event.deltaY * factor)));
  if (dx === 0 && dy === 0) return null;
  return { dx, dy };
}

export function hasLoneSurrogate(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = i + 1 < value.length ? value.charCodeAt(i + 1) : 0;
      if (next < 0xdc00 || next > 0xdfff) return true;
      i++;
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      return true;
    }
  }
  return false;
}

const utf8Encoder = new TextEncoder();

export function utf8ByteLength(value: string): number {
  return utf8Encoder.encode(value).byteLength;
}

export type TextValidationResult =
  | { ok: true; text: string }
  | { ok: false; reason: "empty" | "nul" | "invalid_utf8" | "too_large" };

export function validateTextInput(value: unknown): TextValidationResult {
  if (typeof value !== "string" || value.length === 0) {
    return { ok: false, reason: "empty" };
  }
  if (value.includes("\0")) {
    return { ok: false, reason: "nul" };
  }
  if (hasLoneSurrogate(value)) {
    return { ok: false, reason: "invalid_utf8" };
  }
  if (utf8ByteLength(value) > MAX_INPUT_TEXT_BYTES) {
    return { ok: false, reason: "too_large" };
  }
  return { ok: true, text: value };
}

export type ClipboardValidationResult =
  | { ok: true; text: string }
  | { ok: false; reason: "nul" | "invalid_utf8" | "too_large" };

export function validateClipboardText(value: unknown): ClipboardValidationResult {
  if (typeof value !== "string") {
    return { ok: false, reason: "invalid_utf8" };
  }
  if (value.includes("\0")) {
    return { ok: false, reason: "nul" };
  }
  if (hasLoneSurrogate(value)) {
    return { ok: false, reason: "invalid_utf8" };
  }
  if (utf8ByteLength(value) > MAX_CLIPBOARD_TEXT_BYTES) {
    return { ok: false, reason: "too_large" };
  }
  return { ok: true, text: value };
}

export function parseStreamMessage(raw: string): StreamServerMessage | null {
  if (typeof raw !== "string" || utf8ByteLength(raw) > MAX_CONTROL_JSON_BYTES) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
  const obj = parsed as Record<string, unknown>;
  switch (obj.type) {
    case "hello":
      if (typeof obj.version === "number" && Number.isInteger(obj.version)) {
        return { type: "hello", version: obj.version };
      }
      return null;
    case "frame":
      if (isPositiveInt(obj.width) && isPositiveInt(obj.height)) {
        return { type: "frame", width: obj.width, height: obj.height };
      }
      return null;
    case "error":
      return {
        type: "error",
        code: typeof obj.code === "string" ? obj.code : "error",
        message: typeof obj.message === "string" ? obj.message : "",
      };
    default:
      return null;
  }
}

const BASE64_RE = /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;
const PNG_MAGIC = "\x89PNG\r\n\x1a\n";

function isCursorId(n: unknown): n is number {
  return typeof n === "number" && Number.isInteger(n) && n >= 0 && n <= 0x7fffffff;
}

function isCursorEdge(n: unknown): n is number {
  return typeof n === "number" && Number.isInteger(n) && n >= 1 && n <= MAX_CURSOR_EDGE;
}

/** Validates a "cursor-shape" payload: strict base64 PNG within size caps and a hotspot inside the image. */
export function parseCursorShape(obj: Record<string, unknown>): CursorShape | null {
  const { id, png, hotX, hotY, width, height } = obj;
  if (!isCursorId(id) || id === 0 || !isCursorEdge(width) || !isCursorEdge(height)) return null;
  if (typeof hotX !== "number" || !Number.isInteger(hotX) || hotX < 0 || hotX >= width) return null;
  if (typeof hotY !== "number" || !Number.isInteger(hotY) || hotY < 0 || hotY >= height) return null;
  if (typeof png !== "string" || png.length === 0 || png.length > Math.ceil((MAX_CURSOR_PNG_BYTES * 4) / 3) + 4) return null;
  if (!BASE64_RE.test(png)) return null;
  let head: string;
  try {
    head = atob(png.slice(0, 12));
  } catch {
    return null;
  }
  if (!head.startsWith(PNG_MAGIC)) return null;
  return { id, png, hotX, hotY, width, height };
}

/** CSS cursor value for a shape; falls back to the default arrow if the browser rejects the image. */
export function cursorCss(shape: CursorShape): string {
  return `url(data:image/png;base64,${shape.png}) ${shape.hotX} ${shape.hotY}, default`;
}

/** Shapes the host has sent, by id. Bounded; the oldest entry goes first. */
export class CursorShapeStore {
  private readonly shapes = new Map<number, CursorShape>();

  add(shape: CursorShape): void {
    this.shapes.delete(shape.id);
    this.shapes.set(shape.id, shape);
    if (this.shapes.size > MAX_CURSOR_SHAPES) {
      const oldest = this.shapes.keys().next().value;
      if (oldest !== undefined) this.shapes.delete(oldest);
    }
  }

  get(id: number): CursorShape | undefined {
    return this.shapes.get(id);
  }

  clear(): void {
    this.shapes.clear();
  }
}

/**
 * Places the remote cursor image over the rendered screen image. `rendered` is the displayed image rect in the
 * overlay's own coordinate space; x and y are the normalized hotspot position. The cursor scales with the image.
 */
export function computeCursorOverlayRect(
  rendered: RectLike,
  frame: FrameSize,
  pos: { x: number; y: number },
  shape: Pick<CursorShape, "hotX" | "hotY" | "width" | "height">,
): RectLike | null {
  if (!isPositiveFinite(rendered.width) || !isPositiveFinite(rendered.height) || !isPositiveInt(frame.width)) return null;
  if (!Number.isFinite(pos.x) || !Number.isFinite(pos.y) || !Number.isFinite(rendered.left) || !Number.isFinite(rendered.top)) return null;
  const scale = rendered.width / frame.width;
  return {
    left: rendered.left + pos.x * rendered.width - shape.hotX * scale,
    top: rendered.top + pos.y * rendered.height - shape.hotY * scale,
    width: shape.width * scale,
    height: shape.height * scale,
  };
}

const MAX_DISPLAYS = 16;

/**
 * Strictly validates the hello `displays` list: a missing field means an older host (no list), but a present
 * field must be a well-formed array with indices 0..n-1 in order, or the whole list is dropped.
 */
export function parseDisplays(value: unknown): DisplayInfo[] {
  if (!Array.isArray(value) || value.length > MAX_DISPLAYS) return [];
  const out: DisplayInfo[] = [];
  for (let i = 0; i < value.length; i++) {
    const d = value[i];
    if (!d || typeof d !== "object" || Array.isArray(d)) return [];
    const o = d as Record<string, unknown>;
    if (
      o.index !== i ||
      typeof o.name !== "string" ||
      o.name.length > 128 ||
      !Number.isInteger(o.x) ||
      !Number.isInteger(o.y) ||
      !isPositiveInt(o.width) ||
      !isPositiveInt(o.height) ||
      typeof o.primary !== "boolean"
    ) {
      return [];
    }
    out.push({ index: i, name: o.name, x: o.x as number, y: o.y as number, width: o.width, height: o.height, primary: o.primary });
  }
  return out;
}

/** Picks the remembered display when the host still has it, otherwise the primary monitor (index 0). */
export function resolveDisplay(displays: readonly DisplayInfo[], wanted: number): number {
  return displays.some((d) => d.index === wanted) ? wanted : 0;
}

const DISPLAY_KEY_PREFIX = "agenttree.screen.display.";

/** Reads the display remembered for a machine; storage may be unavailable, so failures mean the primary. */
export function loadDisplayChoice(machine: string): number {
  try {
    const raw = localStorage.getItem(DISPLAY_KEY_PREFIX + machine);
    const n = raw === null ? 0 : Number(raw);
    return Number.isInteger(n) && n >= 0 && n < MAX_DISPLAYS ? n : 0;
  } catch {
    return 0;
  }
}

export function saveDisplayChoice(machine: string, index: number): void {
  try {
    localStorage.setItem(DISPLAY_KEY_PREFIX + machine, String(index));
  } catch {
    // Remembering the choice is a convenience only.
  }
}

export function parseControlMessage(raw: string): ControlServerMessage | null {
  if (typeof raw !== "string" || utf8ByteLength(raw) > MAX_CONTROL_JSON_BYTES) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
  const obj = parsed as Record<string, unknown>;
  switch (obj.type) {
    case "hello":
      if (typeof obj.version === "number" && Number.isInteger(obj.version)) {
        return {
          type: "hello",
          version: obj.version,
          controlAllowed: Boolean(obj.controlAllowed),
          clipboardAllowed: Boolean(obj.clipboardAllowed),
          displays: parseDisplays(obj.displays),
        };
      }
      return null;
    case "control":
      if (obj.state === "granted" || obj.state === "busy" || obj.state === "released") {
        return { type: "control", state: obj.state };
      }
      return null;
    case "clipboard": {
      if (typeof obj.text !== "string") return null;
      const valid = validateClipboardText(obj.text);
      if (!valid.ok) return null;
      const revision = typeof obj.revision === "number" && Number.isFinite(obj.revision) ? obj.revision : undefined;
      return { type: "clipboard", text: valid.text, ...(revision !== undefined ? { revision } : {}) };
    }
    case "cursor-shape": {
      const shape = parseCursorShape(obj);
      return shape ? { type: "cursor-shape", ...shape } : null;
    }
    case "cursor":
      if (
        isCursorId(obj.id) &&
        typeof obj.x === "number" && Number.isFinite(obj.x) && obj.x >= 0 && obj.x <= 1 &&
        typeof obj.y === "number" && Number.isFinite(obj.y) && obj.y >= 0 && obj.y <= 1 &&
        typeof obj.visible === "boolean"
      ) {
        return { type: "cursor", id: obj.id, x: obj.x, y: obj.y, visible: obj.visible };
      }
      return null;
    case "ack":
      if (typeof obj.id === "string" && obj.id.length > 0 && obj.id.length <= 128) {
        return { type: "ack", id: obj.id };
      }
      return null;
    case "error":
      return {
        type: "error",
        code: typeof obj.code === "string" ? obj.code : "error",
        message: typeof obj.message === "string" ? obj.message : "",
      };
    default:
      return null;
  }
}

export interface DecodedFrame {
  url: string;
  width: number;
  height: number;
  sizeChanged: boolean;
}

export interface FrameDecoderQueueOptions {
  onFrameReady: (frame: DecodedFrame) => void;
  onUnsupportedVersion: (version: number) => void;
  onError?: (code: string, message: string) => void;
  createObjectURL?: (blob: Blob) => string;
  revokeObjectURL?: (url: string) => void;
  decodeImage?: (url: string) => Promise<void>;
}

export function defaultDecodeImage(url: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve();
    img.onerror = () => reject(new Error("image decode failed"));
    img.src = url;
    if (typeof img.decode === "function") {
      img.decode().then(resolve, () => {
        // Fallback to onload/onerror if decode() rejects early before load completes.
      });
    }
  });
}

/**
 * Coordinates `/screen/stream/ws` metadata + JPEG pairing and enforces a bounded decode queue:
 * at most 1 frame decoding at a time and at most 1 queued latest frame waiting to replace it.
 */
export function createFrameDecoderQueue(options: FrameDecoderQueueOptions) {
  const createURL = options.createObjectURL ?? ((blob: Blob) => URL.createObjectURL(blob));
  const revokeURL = options.revokeObjectURL ?? ((url: string) => URL.revokeObjectURL(url));
  const decode = options.decodeImage ?? defaultDecodeImage;

  let disposed = false;
  let helloVersion: number | null = null;
  let pendingMeta: FrameSize | null = null;
  let decoding = false;
  let queued: { blob: Blob; meta: FrameSize } | null = null;
  let displayedUrl: string | undefined;
  let displayedSize: FrameSize | null = null;

  const pump = () => {
    if (disposed || decoding || !queued) return;
    const current = queued;
    queued = null;
    decoding = true;
    const nextUrl = createURL(new Blob([current.blob], { type: "image/jpeg" }));

    void decode(nextUrl).then(
      () => {
        if (disposed) {
          revokeURL(nextUrl);
          decoding = false;
          return;
        }
        const prevUrl = displayedUrl;
        const sizeChanged =
          displayedSize !== null &&
          (displayedSize.width !== current.meta.width || displayedSize.height !== current.meta.height);
        displayedUrl = nextUrl;
        displayedSize = { width: current.meta.width, height: current.meta.height };
        if (prevUrl) revokeURL(prevUrl);
        options.onFrameReady({
          url: nextUrl,
          width: current.meta.width,
          height: current.meta.height,
          sizeChanged,
        });
        decoding = false;
        if (!disposed && queued) {
          pump();
        }
      },
      () => {
        revokeURL(nextUrl);
        decoding = false;
        if (!disposed && queued) {
          pump();
        }
      },
    );
  };

  return {
    handleText(raw: string): void {
      if (disposed) return;
      const msg = parseStreamMessage(raw);
      if (!msg) {
        pendingMeta = null;
        return;
      }
      if (msg.type === "hello") {
        helloVersion = msg.version;
        pendingMeta = null;
        if (msg.version !== PROTOCOL_VERSION) {
          options.onUnsupportedVersion(msg.version);
        }
        return;
      }
      if (msg.type === "error") {
        pendingMeta = null;
        options.onError?.(msg.code, msg.message);
        return;
      }
      if (msg.type === "frame") {
        if (helloVersion !== PROTOCOL_VERSION) return;
        pendingMeta = { width: msg.width, height: msg.height };
      }
    },

    handleBinary(data: unknown): void {
      if (disposed || helloVersion !== PROTOCOL_VERSION || !pendingMeta) {
        pendingMeta = null;
        return;
      }
      const meta = pendingMeta;
      pendingMeta = null;
      const blob =
        data instanceof Blob
          ? data
          : data instanceof ArrayBuffer
            ? new Blob([data], { type: "image/jpeg" })
            : null;
      if (!blob) return;

      // Replace any waiting undecoded frame so slow decoders never accumulate backlog.
      queued = { blob, meta };
      pump();
    },

    dispose(): void {
      disposed = true;
      pendingMeta = null;
      queued = null;
      if (displayedUrl) {
        revokeURL(displayedUrl);
        displayedUrl = undefined;
      }
      displayedSize = null;
    },
  };
}

export interface PendingClick {
  button: PointerButton;
  downX: number;
  downY: number;
  lastX: number;
  lastY: number;
  upX?: number;
  upY?: number;
  released: boolean;
  width: number;
  height: number;
}

/**
 * Tracks held keys/buttons, pending initial click before control is granted,
 * and clipboard echo suppression / ack-before-paste state.
 */
export class RemoteInputSession {
  readonly heldKeys = new Set<string>();
  readonly heldButtons = new Set<PointerButton>();
  lastPointer: { x: number; y: number; width: number; height: number } | null = null;
  pendingClick: PendingClick | null = null;

  private lastRevision = -1;
  private lastRemoteClipboardText: string | undefined;
  private pendingPasteId: string | null = null;
  private nextId = 0;

  recordPointerDown(button: PointerButton, coords: { x: number; y: number; width: number; height: number }): ControlClientMessage {
    this.heldButtons.add(button);
    this.lastPointer = coords;
    return {
      type: "pointer",
      kind: "down",
      x: coords.x,
      y: coords.y,
      button,
      width: coords.width,
      height: coords.height,
    };
  }

  recordPointerMove(coords: { x: number; y: number; width: number; height: number }): ControlClientMessage {
    this.lastPointer = coords;
    return {
      type: "pointer",
      kind: "move",
      x: coords.x,
      y: coords.y,
      width: coords.width,
      height: coords.height,
    };
  }

  recordPointerUp(button: PointerButton, coords: { x: number; y: number; width: number; height: number }): ControlClientMessage | null {
    if (!this.heldButtons.has(button)) return null;
    this.heldButtons.delete(button);
    this.lastPointer = coords;
    return {
      type: "pointer",
      kind: "up",
      x: coords.x,
      y: coords.y,
      button,
      width: coords.width,
      height: coords.height,
    };
  }

  recordKeyDown(code: string): ControlClientMessage | null {
    if (!isAllowedKeyCode(code)) return null;
    this.heldKeys.add(code);
    return { type: "key", code, down: true };
  }

  recordKeyUp(code: string): ControlClientMessage | null {
    if (!isAllowedKeyCode(code) || !this.heldKeys.has(code)) return null;
    this.heldKeys.delete(code);
    return { type: "key", code, down: false };
  }

  /**
   * Releases all currently held keys and mouse buttons, returning the release messages
   * so no stuck key or stuck button remains on blur, toolbar action, or frame resize.
   */
  drainHeldInputs(currentFrame?: FrameSize | null): ControlClientMessage[] {
    const messages: ControlClientMessage[] = [];
    const fallbackCoords = this.lastPointer ?? { x: 0, y: 0, width: 1, height: 1 };
    const width =
      currentFrame && isPositiveInt(currentFrame.width) ? currentFrame.width : fallbackCoords.width;
    const height =
      currentFrame && isPositiveInt(currentFrame.height) ? currentFrame.height : fallbackCoords.height;
    for (const button of this.heldButtons) {
      messages.push({
        type: "pointer",
        kind: "up",
        x: fallbackCoords.x,
        y: fallbackCoords.y,
        button,
        width,
        height,
      });
    }
    this.heldButtons.clear();

    for (const code of this.heldKeys) {
      messages.push({ type: "key", code, down: false });
    }
    this.heldKeys.clear();
    this.pendingClick = null;
    return messages;
  }

  startPendingClick(button: PointerButton, coords: { x: number; y: number; width: number; height: number }): void {
    this.pendingClick = {
      button,
      downX: coords.x,
      downY: coords.y,
      lastX: coords.x,
      lastY: coords.y,
      released: false,
      width: coords.width,
      height: coords.height,
    };
  }

  updatePendingClickMove(coords: { x: number; y: number; width: number; height: number }): void {
    if (!this.pendingClick || this.pendingClick.released) return;
    if (this.pendingClick.width !== coords.width || this.pendingClick.height !== coords.height) {
      this.pendingClick = null;
      return;
    }
    this.pendingClick.lastX = coords.x;
    this.pendingClick.lastY = coords.y;
  }

   finishPendingClickUp(button: PointerButton, coords: { x: number; y: number; width: number; height: number }): void {
    if (!this.pendingClick || this.pendingClick.button !== button || this.pendingClick.released) return;
    this.pendingClick.released = true;
    this.pendingClick.upX = coords.x;
    this.pendingClick.upY = coords.y;
  }

  /**
   * Flushes a pending initial click once control is granted.
   * Ensures the first click is neither dropped nor injected twice.
   */
  flushPendingClick(currentFrame: FrameSize | null): ControlClientMessage[] {
    const pending = this.pendingClick;
    this.pendingClick = null;
    if (!pending || !currentFrame) return [];
    if (pending.width !== currentFrame.width || pending.height !== currentFrame.height) {
      return [];
    }
    const messages: ControlClientMessage[] = [
      {
        type: "pointer",
        kind: "down",
        x: pending.downX,
        y: pending.downY,
        button: pending.button,
        width: pending.width,
        height: pending.height,
      },
    ];
    this.lastPointer = {
      x: pending.lastX,
      y: pending.lastY,
      width: pending.width,
      height: pending.height,
    };
    if (pending.released) {
      const upX = pending.upX ?? pending.lastX;
      const upY = pending.upY ?? pending.lastY;
      messages.push({
        type: "pointer",
        kind: "up",
        x: upX,
        y: upY,
        button: pending.button,
        width: pending.width,
        height: pending.height,
      });
      this.lastPointer = { x: upX, y: upY, width: pending.width, height: pending.height };
    } else {
      this.heldButtons.add(pending.button);
      if (pending.lastX !== pending.downX || pending.lastY !== pending.downY) {
        messages.push({
          type: "pointer",
          kind: "move",
          x: pending.lastX,
          y: pending.lastY,
          width: pending.width,
          height: pending.height,
        });
      }
    }
    return messages;
  }

  /**
   * Processes an incoming server `clipboard` message with revision and content deduplication.
   * Returns true if this is a new clipboard update that should update the client state.
   */
  acceptRemoteClipboard(text: string, revision?: number): boolean {
    if (revision !== undefined) {
      if (revision <= this.lastRevision) {
        return false;
      }
      this.lastRevision = revision;
    }
    if (this.lastRemoteClipboardText === text) {
      return false;
    }
    this.lastRemoteClipboardText = text;
    return true;
  }

  /**
   * Explicit writes must reach the server even when a previous update had the same text.
   */
  prepareClipboardSet(
    text: string,
    options?: { pasteAfterAck?: boolean },
  ): { message: ControlClientMessage; id: string } | null {
    const pasteAfterAck = Boolean(options?.pasteAfterAck);
    const id = `cb-${++this.nextId}`;
    this.lastRemoteClipboardText = text;
    if (pasteAfterAck) {
      this.pendingPasteId = id;
    }
    return {
      id,
      message: { type: "clipboard-set", text, id },
    };
  }

  /**
   * Handles a server `ack` message. If the ack matches a pending paste operation,
   * returns the Ctrl+V key sequence to execute on the remote desktop.
   */
  consumeClipboardAck(id: string): ControlClientMessage[] {
    if (!this.pendingPasteId || this.pendingPasteId !== id) {
      return [];
    }
    this.pendingPasteId = null;
    const ctrlAlreadyHeld = this.heldKeys.has("ControlLeft") || this.heldKeys.has("ControlRight");
    if (ctrlAlreadyHeld) {
      return [
        { type: "key", code: "KeyV", down: true },
        { type: "key", code: "KeyV", down: false },
      ];
    }
    return [
      { type: "key", code: "ControlLeft", down: true },
      { type: "key", code: "KeyV", down: true },
      { type: "key", code: "KeyV", down: false },
      { type: "key", code: "ControlLeft", down: false },
    ];
  }

  resetClipboardState(): void {
    this.pendingPasteId = null;
    this.lastRevision = -1;
    this.lastRemoteClipboardText = undefined;
  }

  cancelPendingPaste(): void {
    this.pendingPasteId = null;
  }

  resetAll(): void {
    this.heldKeys.clear();
    this.heldButtons.clear();
    this.lastPointer = null;
    this.pendingClick = null;
    this.resetClipboardState();
  }
}
