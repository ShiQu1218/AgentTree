import { expect, test } from "vitest";
import { agentStopped, sessionOffer } from "./terminalSession";

test("session offers keep a valid generation and running flag", () => {
  expect(sessionOffer({ machine: "m", sessionId: "abc", generation: 3, running: true })).toEqual({ machine: "m", sessionId: "abc", generation: 3, running: true });
  expect(sessionOffer({ machine: "m", sessionId: "abc" })).toEqual({ machine: "m", sessionId: "abc" });
  expect(sessionOffer({ machine: "m", sessionId: "abc", generation: -1, running: "yes" })).toEqual({ machine: "m", sessionId: "abc" });
  expect(sessionOffer({ machine: "m", sessionId: "../x" })).toBeUndefined();
});

test("exited agents count as stopped so opening the terminal restarts them", () => {
  const value = { machine: "m", sessionId: "abc", generation: 1, running: true };
  expect(agentStopped(value, { state: "ok", message: "Exited (0)" })).toBe(true);
  expect(agentStopped({ ...value, running: false }, { state: "ok" })).toBe(true);
  expect(agentStopped(value, { state: "ok", message: "Not started" })).toBe(true);
  expect(agentStopped(undefined, { state: "ok" })).toBe(true);
  expect(agentStopped(value, { state: "ok" })).toBe(false);
  expect(agentStopped(value, { state: "ok", message: "Restart to apply" })).toBe(false);
});
