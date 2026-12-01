import { describe, expect, test } from "vitest";
import { lastSeenAgo } from "./lastSeen";

const now = Date.parse("2026-12-02T12:00:00Z");

describe("lastSeenAgo", () => {
  test("picks the largest whole unit", () => {
    expect(lastSeenAgo("2026-12-02T11:59:30Z", now, "en")).toBe("30 seconds ago");
    expect(lastSeenAgo("2026-12-02T11:55:00Z", now, "en")).toBe("5 minutes ago");
    expect(lastSeenAgo("2026-12-02T09:00:00Z", now, "en")).toBe("3 hours ago");
    expect(lastSeenAgo("2026-11-29T12:00:00Z", now, "en")).toBe("3 days ago");
  });

  test("speaks the page language", () => {
    expect(lastSeenAgo("2026-12-02T11:55:00Z", now, "zh-Hant")).toBe("5 分鐘前");
  });

  test("a clock slightly ahead reads as now, not the future", () => {
    expect(lastSeenAgo("2026-12-02T12:00:05Z", now, "en")).toBe("now");
  });

  test("returns null for a missing or invalid time", () => {
    expect(lastSeenAgo(undefined, now, "en")).toBeNull();
    expect(lastSeenAgo("not a time", now, "en")).toBeNull();
  });
});
