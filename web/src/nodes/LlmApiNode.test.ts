import { describe, expect, test } from "vitest";
import { BUILTIN_TYPES } from "../graph";
import { buildCurlCommand, buildQrPayload, staleDefaultModel } from "./llmApi";
import { qrSvgMatrix } from "./QrCode";

const URL = "https://llm.example.com/v1";

describe("buildQrPayload", () => {
  test("pairing mode embeds url, key and the default model alias", () => {
    expect(buildQrPayload(URL, "at_abc123", "pairing")).toBe('{"url":"https://llm.example.com/v1","apiKey":"at_abc123","model":"default"}');
  });

  test("url mode never contains the key", () => {
    const payload = buildQrPayload(URL, "at_abc123", "url");
    expect(payload).toBe(URL);
    expect(payload).not.toContain("at_abc123");
  });
});

describe("qrSvgMatrix", () => {
  test("is a square matrix of at least version 1 with dark modules", () => {
    const matrix = qrSvgMatrix(URL);
    expect(matrix.length).toBeGreaterThanOrEqual(21);
    expect(matrix.every((row) => row.length === matrix.length)).toBe(true);
    expect(matrix.flat().some(Boolean)).toBe(true);
    expect(matrix.flat().some((dark) => !dark)).toBe(true);
  });
});

describe("buildCurlCommand", () => {
  test("targets chat/completions with bearer auth and the model", () => {
    const cmd = buildCurlCommand(URL, "at_abc123", "default");
    expect(cmd.startsWith("curl ")).toBe(true);
    expect(cmd).toContain("https://llm.example.com/v1/chat/completions");
    expect(cmd).toContain("Authorization: Bearer at_abc123");
    expect(cmd).toContain('"model":"default"');
  });

  test("a trailing slash on the url does not double up", () => {
    expect(buildCurlCommand(`${URL}/`, "k", "m")).toContain("/v1/chat/completions");
    expect(buildCurlCommand(`${URL}/`, "k", "m")).not.toContain("//chat");
  });

  test("single quotes in values cannot break out of the shell argument", () => {
    const cmd = buildCurlCommand(URL, "k", "it's");
    // The model sits inside the JSON body, which is one quoted shell argument: ... it'\''s ...
    expect(cmd).toContain(`-d '{"model":"it'\\''s","messages":[{"role":"user","content":"Hello"}]}'`);
  });
});

describe("staleDefaultModel", () => {
  const models = [{ id: "a" }, { id: "b" }];
  test("is false when unset or still wired", () => {
    expect(staleDefaultModel("", models)).toBe(false);
    expect(staleDefaultModel(undefined, models)).toBe(false);
    expect(staleDefaultModel("b", models)).toBe(false);
  });
  test("is true when the named id is no longer wired", () => {
    expect(staleDefaultModel("gone", models)).toBe(true);
    expect(staleDefaultModel("gone", [])).toBe(true);
  });
});

describe("BUILTIN_TYPES llm-api", () => {
  const type = BUILTIN_TYPES["llm-api"];
  const field = (name: string) => type.fields?.find((f) => f.name === name);

  test("matches the Go built-in definition", () => {
    expect(type.face).toBe("llm-api");
    expect(type.inputs).toEqual([{ name: "host", type: "host" }, { name: "llm", type: "llm", many: true }]);
    expect(field("enabled")?.default).toBe(false);
    expect(field("access")?.options).toEqual(["tailnet", "lan", "cloudflare", "local"]);
    expect(field("port")?.default).toBe(7720);
  });

  test("exposure fields are loopback-only; defaultModel is not", () => {
    for (const name of ["enabled", "access", "port", "publicUrl", "allowCors"]) expect(field(name)?.loopbackOnly).toBe(true);
    expect(field("defaultModel")?.loopbackOnly).toBeUndefined();
  });
});
