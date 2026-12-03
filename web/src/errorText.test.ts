import { afterEach, expect, test, vi } from "vitest";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
});

async function load(browserLanguage: string) {
  vi.stubGlobal("navigator", { language: browserLanguage });
  vi.resetModules();
  const i18n = await import("./i18n");
  const api = await import("./api");
  return { ...i18n, ...api };
}

function respond(status: number, body: unknown) {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } })));
}

test("an API error keeps the server's error code", async () => {
  const { listPlugins, ApiError } = await load("en-US");
  respond(502, { error: { code: "offline", message: "That computer is offline." } });
  const reason = await listPlugins("m").catch((e: unknown) => e);
  expect(reason).toBeInstanceOf(ApiError);
  expect((reason as InstanceType<typeof ApiError>).code).toBe("offline");
  expect((reason as InstanceType<typeof ApiError>).status).toBe(502);
});

test("a known error code is shown in Traditional Chinese", async () => {
  const { errorText, ApiError, text } = await load("zh-TW");
  expect(errorText(new ApiError("That computer is offline.", 502, "offline"))).toBe("那台電腦已離線。");
  expect(errorText(new ApiError("", 0))).toBe(text.requestFailed);
});

test("an unknown code keeps the server's message, and other errors use the fallback", async () => {
  const { errorText, ApiError, text } = await load("zh-TW");
  expect(errorText(new ApiError("Plugin manifest is invalid: x", 400, "invalid"))).toBe("Plugin manifest is invalid: x");
  expect(errorText(new Error("boom"), text.optionsFailed)).toBe(text.optionsFailed);
  expect(errorText(new ApiError("Odd peer", 500, "constructor"))).toBe("Odd peer");
  // node_limit carries two different sentences (count and size), so it is not translated.
  expect(errorText(new ApiError("The nodes on this computer hold too much text.", 400, "node_limit"))).toBe("The nodes on this computer hold too much text.");
});

test("English keeps the server's message for a known code", async () => {
  const { errorText, ApiError } = await load("en-US");
  expect(errorText(new ApiError("That computer is offline.", 502, "offline"))).toBe("That computer is offline.");
});
