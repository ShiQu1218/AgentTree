/** Keys a phone's soft keyboard lacks, sent from the terminal's accessory bar. */
export const ACCESSORY_KEYS = ["Escape", "Tab", "CtrlC", "ArrowLeft", "ArrowDown", "ArrowUp", "ArrowRight"] as const;
export type AccessoryKey = (typeof ACCESSORY_KEYS)[number];

export interface Modifiers {
  ctrl: boolean;
  alt: boolean;
}

const ARROW_FINAL: Record<string, string> = { ArrowUp: "A", ArrowDown: "B", ArrowRight: "C", ArrowLeft: "D" };

/** The bytes a key sends; arrows follow the terminal's cursor key mode (DECCKM) as a keyboard would. */
export function keySequence(key: AccessoryKey, applicationCursor: boolean): string {
  if (key === "Escape") return "\x1b";
  if (key === "Tab") return "\t";
  if (key === "CtrlC") return "\x03";
  return (applicationCursor ? "\x1bO" : "\x1b[") + ARROW_FINAL[key];
}

// Ctrl on these punctuation keys sends the C0 control a terminal keyboard sends.
const CTRL_PUNCTUATION: Record<string, string> = { "@": "\x00", " ": "\x00", "[": "\x1b", "\\": "\x1c", "]": "\x1d", "^": "\x1e", "_": "\x1f", "?": "\x7f" };

/**
 * Applies latched Ctrl and Alt to one typed character, as a hardware keyboard would.
 * Longer input, such as a paste or an IME commit, is returned unchanged.
 */
export function applyModifiers(data: string, mods: Modifiers): string {
  if (data.length !== 1 || (!mods.ctrl && !mods.alt)) return data;
  let out = data;
  if (mods.ctrl) {
    if (/^[a-z]$/i.test(data)) out = String.fromCharCode(data.toUpperCase().charCodeAt(0) & 0x1f);
    else out = CTRL_PUNCTUATION[data] ?? data;
  }
  return mods.alt ? "\x1b" + out : out;
}
