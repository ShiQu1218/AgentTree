import { describe, expect, it } from "vitest";
import { elevationSettled } from "./nodes/ElevationSetting";

describe("elevationSettled", () => {
  it("waits until the task is registered and the restarted daemon runs elevated", () => {
    expect(elevationSettled({ supported: true, enabled: true, running: false }, true)).toBe(false);
    expect(elevationSettled({ supported: true, enabled: true, running: true }, true)).toBe(true);
  });
  it("waits until the standard daemon is back when turning it off", () => {
    expect(elevationSettled({ supported: true, enabled: false, running: true }, false)).toBe(false);
    expect(elevationSettled({ supported: true, enabled: false, running: false }, false)).toBe(true);
  });
});
