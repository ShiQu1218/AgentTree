// Pure helpers for the llm-api face: what Call("info") returns and the strings built from it.

export interface LlmEndpoint {
  mode: string;
  /** Stable ID the face translates: local, tailnetIp, tailnetDns, tailscaleServe, lan or public. */
  kind: string;
  /** English fallback for a kind the face does not know. */
  label: string;
  url: string;
  https: boolean;
}

export interface LlmModel {
  id: string;
  upstreamModel: string;
  source: string;
  online: boolean;
  default: boolean;
}

/** The reply of Call("info"). apiKey is absent unless this is the node's own computer. */
export interface LlmInfo {
  running: boolean;
  enabled: boolean;
  access: string;
  listenAddrs: string[];
  port: number;
  apiKey?: string;
  apiKeyRestricted?: boolean;
  endpoints: LlmEndpoint[];
  primaryUrl: string;
  cloudflaredCmd?: string;
  tailscaleServeCmd?: string;
  models: LlmModel[];
  error?: string;
}

export type QrMode = "pairing" | "url";

/** What a QR code carries: the URL alone, or a JSON blob a companion app can import. */
export function buildQrPayload(url: string, apiKey: string, mode: QrMode): string {
  return mode === "url" ? url : JSON.stringify({ url, apiKey, model: "default" });
}

const shellQuote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

/** A copy-paste smoke test for the endpoint (POSIX shell quoting). */
export function buildCurlCommand(url: string, apiKey: string, model: string): string {
  const body = JSON.stringify({ model, messages: [{ role: "user", content: "Hello" }] });
  return [
    `curl ${shellQuote(`${url.replace(/\/+$/, "")}/chat/completions`)}`,
    `-H ${shellQuote(`Authorization: Bearer ${apiKey}`)}`,
    "-H 'Content-Type: application/json'",
    `-d ${shellQuote(body)}`,
  ].join(" ");
}

/** True when defaultModel names an ID that no wired model carries any more. */
export function staleDefaultModel(defaultModel: unknown, models: { id: string }[]): boolean {
  return typeof defaultModel === "string" && defaultModel.trim() !== "" && !models.some((m) => m.id === defaultModel.trim());
}

/** Plain HTTP to something other than this computer: phone apps usually refuse it. */
export function isInsecureRemote(url: string): boolean {
  try {
    const u = new URL(url);
    return u.protocol === "http:" && u.hostname !== "127.0.0.1" && u.hostname !== "localhost";
  } catch {
    return false;
  }
}
