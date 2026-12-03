import { describe, expect, it } from "vitest";
import { ACCESSORY_KEYS, applyModifiers, keySequence } from "./terminalKeys";

describe("keySequence", () => {
  it("sends the control bytes of Esc, Tab and Ctrl+C", () => {
    expect(keySequence("Escape", false)).toBe("\x1b");
    expect(keySequence("Tab", false)).toBe("\t");
    expect(keySequence("CtrlC", false)).toBe("\x03");
  });

  it("follows the cursor key mode for arrows", () => {
    expect(keySequence("ArrowUp", false)).toBe("\x1b[A");
    expect(keySequence("ArrowLeft", false)).toBe("\x1b[D");
    expect(keySequence("ArrowDown", true)).toBe("\x1bOB");
    expect(keySequence("ArrowRight", true)).toBe("\x1bOC");
  });

  it("has a sequence for every bar key", () => {
    for (const key of ACCESSORY_KEYS) expect(keySequence(key, false).length).toBeGreaterThan(0);
  });
});

describe("applyModifiers", () => {
  it("returns input unchanged without modifiers", () => {
    expect(applyModifiers("c", { ctrl: false, alt: false })).toBe("c");
  });

  it("turns a letter into its control character with Ctrl, in either case", () => {
    expect(applyModifiers("c", { ctrl: true, alt: false })).toBe("\x03");
    expect(applyModifiers("D", { ctrl: true, alt: false })).toBe("\x04");
  });

  it("maps Ctrl on punctuation to C0 controls", () => {
    expect(applyModifiers("[", { ctrl: true, alt: false })).toBe("\x1b");
    expect(applyModifiers(" ", { ctrl: true, alt: false })).toBe("\x00");
    expect(applyModifiers("1", { ctrl: true, alt: false })).toBe("1");
  });

  it("prefixes Escape with Alt, after Ctrl", () => {
    expect(applyModifiers("b", { ctrl: false, alt: true })).toBe("\x1bb");
    expect(applyModifiers("x", { ctrl: true, alt: true })).toBe("\x1b\x18");
  });

  it("leaves pastes and IME commits alone", () => {
    expect(applyModifiers("hello", { ctrl: true, alt: true })).toBe("hello");
    expect(applyModifiers("", { ctrl: true, alt: false })).toBe("");
  });
});
