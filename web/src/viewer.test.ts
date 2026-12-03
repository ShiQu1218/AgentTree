import { describe, expect, it } from "vitest";
import { hostControls, viewerFrom } from "./viewer";

describe("viewerFrom", () => {
  it("reads a remote viewer and drops any address it was sent", () => {
    expect(viewerFrom({ loopback: false, mobileUrl: "http://alpha.ts.net:7700/" })).toEqual({ loopback: false });
  });

  it("keeps the phone address for the loopback canvas", () => {
    expect(viewerFrom({ loopback: true, mobileUrl: "http://alpha.ts.net:7700/" })).toEqual({ loopback: true, mobileUrl: "http://alpha.ts.net:7700/" });
  });

  it("ignores an address that is not http(s)", () => {
    expect(viewerFrom({ loopback: true, mobileUrl: "javascript:alert(1)" })).toEqual({ loopback: true });
  });

  it("defaults to the loopback canvas when the answer is missing or unexpected", () => {
    expect(viewerFrom(null)).toEqual({ loopback: true });
    expect(viewerFrom("<!doctype html>")).toEqual({ loopback: true });
    expect(viewerFrom({})).toEqual({ loopback: true });
  });
});

describe("hostControls", () => {
  it("allows this computer's settings on its own loopback canvas only", () => {
    expect(hostControls({ self: true }, { loopback: true })).toBe(true);
    expect(hostControls({ self: true }, { loopback: false })).toBe(false);
    expect(hostControls({ self: false }, { loopback: true })).toBe(false);
  });
});
