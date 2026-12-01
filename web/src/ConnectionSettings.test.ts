import { expect, test } from "vitest";
import { canSaveCloudflare } from "./ConnectionSettings";
import type { CloudflareSettingsResponse } from "./api";

test("cloudflare settings cannot be saved until they load", () => {
  expect(canSaveCloudflare(undefined, false)).toBe(false);
  expect(canSaveCloudflare(undefined, true)).toBe(false);
  const loaded = { machine: "m", configured: true, secretSet: true } as CloudflareSettingsResponse;
  expect(canSaveCloudflare(loaded, false)).toBe(true);
  expect(canSaveCloudflare(loaded, true)).toBe(true);
});

test("an unreadable saved config is never deleted by an accidental disabled save", () => {
  const unreadable = { machine: "m", configured: false, secretSet: false, error: "invalid cloudflare.json" } as CloudflareSettingsResponse;
  expect(canSaveCloudflare(unreadable, false)).toBe(false);
  expect(canSaveCloudflare(unreadable, true)).toBe(true);
});
