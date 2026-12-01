import { describe, expect, test } from "vitest";
import { filterGroups, nextQuery } from "./menuFilter";

const run = () => {};
const groups = [
  { key: "nA", label: "alpha", items: [{ key: "load", label: "Load", run }, { key: "term", label: "Terminal", run }] },
  { key: "nB", label: "beta", items: [{ key: "lms", label: "LM Studio", run }, { key: "ws", label: "Workspace", run }] },
];

describe("filterGroups", () => {
  test("keeps every item for an empty query", () => {
    expect(filterGroups(groups, "")).toBe(groups);
  });

  test("matches any part of the label, ignoring case, and drops empty groups", () => {
    expect(filterGroups(groups, "st").map((g) => [g.key, g.items.map((i) => i.key)])).toEqual([["nB", ["lms"]]]);
    expect(filterGroups(groups, "TERM").map((g) => g.items.map((i) => i.key))).toEqual([["term"]]);
  });

  test("matches every word, in any order", () => {
    expect(filterGroups(groups, "studio lm").flatMap((g) => g.items.map((i) => i.key))).toEqual(["lms"]);
  });
});

describe("nextQuery", () => {
  test("adds a typed character and removes one on Backspace", () => {
    expect(nextQuery("lo", { key: "a" })).toBe("loa");
    expect(nextQuery("lo", { key: "Backspace" })).toBe("l");
  });

  test("ignores keys that are not text or are shortcuts", () => {
    expect(nextQuery("lo", { key: "ArrowDown" })).toBeNull();
    expect(nextQuery("lo", { key: "c", ctrlKey: true })).toBeNull();
    expect(nextQuery("", { key: " " })).toBeNull();
    expect(nextQuery("", { key: "Backspace" })).toBeNull();
  });
});
