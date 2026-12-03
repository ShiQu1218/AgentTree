import { describe, expect, it } from "vitest";
import { keyboardInset, trackVisualViewport } from "./viewport";

describe("keyboardInset", () => {
  it("is zero without a keyboard", () => {
    expect(keyboardInset(800, 800, 0)).toBe(0);
  });

  it("is the covered height when a keyboard opens", () => {
    expect(keyboardInset(800, 500, 0)).toBe(300);
  });

  it("accounts for a visual viewport scrolled down, and never goes negative", () => {
    expect(keyboardInset(800, 500, 100)).toBe(200);
    expect(keyboardInset(800, 900, 0)).toBe(0);
  });
});

describe("trackVisualViewport", () => {
  it("does nothing without a visual viewport", () => {
    expect(trackVisualViewport({ visualViewport: null } as unknown as Window)).toBeTypeOf("function");
  });

  it("publishes the visible height and keyboard inset, and stops on cleanup", () => {
    const listeners = new Map<string, () => void>();
    const props = new Map<string, string>();
    const viewport = {
      height: 500,
      offsetTop: 0,
      addEventListener: (type: string, fn: () => void) => listeners.set(type, fn),
      removeEventListener: (type: string) => listeners.delete(type),
    };
    const win = { innerHeight: 800, visualViewport: viewport, document: { documentElement: { style: { setProperty: (k: string, v: string) => props.set(k, v) } } } } as unknown as Window;
    const stop = trackVisualViewport(win);
    expect(props.get("--app-height")).toBe("500px");
    expect(props.get("--keyboard-inset")).toBe("300px");
    viewport.height = 800;
    listeners.get("resize")!();
    expect(props.get("--keyboard-inset")).toBe("0px");
    stop();
    expect(listeners.size).toBe(0);
  });
});
