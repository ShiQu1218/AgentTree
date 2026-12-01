import type { FieldDef } from "../api";
import type { NodeData } from "../graph";

export type FrameMessage =
  | { agenttree: 1; type: "ready" }
  | { agenttree: 1; type: "setField"; name: string; value: unknown }
  | { agenttree: 1; type: "call"; requestId: string; name: string; args: unknown }
  | { agenttree: 1; type: "resize"; width: number; height: number };

export function validFieldValue(field: FieldDef, value: unknown): boolean {
  if (value === null) return true;
  if (field.widget === "toggle") return typeof value === "boolean";
  if (field.widget === "number") return typeof value === "number" && Number.isFinite(value);
  return typeof value === "string" && new TextEncoder().encode(value).length <= 4096;
}

export function frameMessage(raw: unknown): FrameMessage | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const m = raw as Record<string, unknown>;
  if (m.agenttree !== 1) return null;
  switch (m.type) {
    case "ready": return m as FrameMessage;
    case "resize":
      return typeof m.width === "number" && Number.isFinite(m.width) && typeof m.height === "number" && Number.isFinite(m.height) ? m as FrameMessage : null;
    case "setField":
      return typeof m.name === "string" && /^[a-z][a-zA-Z0-9]{0,31}$/.test(m.name) && "value" in m ? m as FrameMessage : null;
    case "call":
      if (typeof m.requestId !== "string" || m.requestId.length < 1 || m.requestId.length > 128 || typeof m.name !== "string" || !/^[a-zA-Z0-9_.-]{1,64}$/.test(m.name) || m.name === "." || m.name === "..") return null;
      try {
        const args = JSON.stringify(m.args);
        return args !== undefined && new TextEncoder().encode(args).length <= 64 * 1024 ? m as FrameMessage : null;
      } catch { return null; }
    default: return null;
  }
}

/** Send only this node and omit secret values, including defaults in its type. */
export function frameData(data: NodeData, theme: "dark" | "light") {
  const fields = data.type?.fields ?? [];
  return {
    node: { ...data.node, fields: Object.fromEntries(fields.filter((f) => !f.secret && Object.hasOwn(data.node.fields, f.name)).map((f) => [f.name, data.node.fields[f.name]])) },
    nodeType: data.type && { ...data.type, fields: fields.map((f) => f.secret ? { name: f.name, widget: f.widget, label: f.label, secret: true } : f) },
    state: data.state,
    offline: data.offline,
    theme,
  };
}

/** Returns the payload to post when it differs from the last one sent, so re-renders with equal data do not reset plugin input. */
export function frameUpdate(lastSent: string | undefined, data: NodeData, theme: "dark" | "light"): { serialized: string; payload: ReturnType<typeof frameData> } | null {
  const payload = frameData(data, theme);
  const serialized = JSON.stringify(payload);
  return serialized === lastSent ? null : { serialized, payload };
}
