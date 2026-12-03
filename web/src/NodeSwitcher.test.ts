import { describe, expect, it } from "vitest";
import { loadSummary } from "./NodeSwitcher";
import { text } from "./i18n";

describe("loadSummary", () => {
  it("is empty before any load arrives", () => {
    expect(loadSummary(undefined)).toBe("");
  });

  it("shows CPU, memory and GPU it has", () => {
    const line = loadSummary({ cpuPercent: 41.6, memoryUsedBytes: 4 * 1024 ** 3, memoryTotalBytes: 16 * 1024 ** 3, gpu: { name: "g", usagePercent: 9.2, vramUsedBytes: null, vramTotalBytes: null } });
    expect(line).toContain(`${text.cpu} 42%`);
    expect(line).toContain(text.memory);
    expect(line).toContain("GPU 9%");
  });

  it("skips what is unknown", () => {
    expect(loadSummary({ cpuPercent: null, memoryUsedBytes: null, memoryTotalBytes: null, gpu: null })).toBe("");
  });
});
