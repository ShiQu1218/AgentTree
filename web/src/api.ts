// Shapes and calls shared with the daemon. The browser only ever talks to the
// daemon that served this page; that daemon forwards to other computers.

export type MachineState = "online" | "offline" | "incompatible";

export interface Machine {
  id: string;
  name: string;
  dnsName: string;
  os: string;
  state: MachineState;
  self: boolean;
  version: string;
  protocol: number;
}

export interface Ref {
  machine: string;
  node: string;
  port: string;
}

export interface Position {
  x: number;
  y: number;
}

export interface GraphNode {
  id: string;
  type: string;
  title: string;
  fields: Record<string, unknown>;
  inputs: Record<string, Ref[]>;
  position: Position;
}

export interface Gpu {
  name: string;
  usagePercent: number | null;
  vramUsedBytes: number | null;
  vramTotalBytes: number | null;
}

export interface Metrics {
  collectedAt?: string;
  cpuPercent: number | null;
  memoryUsedBytes: number | null;
  memoryTotalBytes: number | null;
  gpu: Gpu | null;
}

export interface ServerEvent {
  type: string;
  machine?: string;
  data: unknown;
}

export const EVENT_TYPES = ["machines", "snapshot", "node", "node.deleted", "metrics"] as const;

export type NewNode = Pick<GraphNode, "type" | "title" | "position" | "inputs">;
export type NodePatch = Partial<Pick<GraphNode, "title" | "position">>;

/** An error whose message is safe to show to the person using the canvas. */
export class ApiError extends Error {}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError("");
  }
  if (response.status === 204) {
    return undefined as T;
  }
  const payload: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const message = (payload as { error?: { message?: unknown } } | null)?.error?.message;
    throw new ApiError(typeof message === "string" ? message : "");
  }
  return payload as T;
}

function nodesPath(machine: string, id?: string): string {
  const base = `/api/v1/m/${encodeURIComponent(machine)}/nodes`;
  return id === undefined ? base : `${base}/${encodeURIComponent(id)}`;
}

export function createNode(machine: string, node: NewNode): Promise<GraphNode> {
  return request("POST", nodesPath(machine), node);
}

export function patchNode(machine: string, id: string, patch: NodePatch): Promise<GraphNode> {
  return request("PATCH", nodesPath(machine, id), patch);
}

export function deleteNode(machine: string, id: string): Promise<void> {
  return request("DELETE", nodesPath(machine, id));
}

/**
 * Opens the event stream. The browser reconnects by itself; each reconnect
 * starts with the machine list and a snapshot per machine.
 */
export function connect(onEvent: (event: ServerEvent) => void, onStatus: (connected: boolean) => void): () => void {
  const source = new EventSource("/api/v1/events");
  source.onopen = () => onStatus(true);
  source.onerror = () => onStatus(false);
  for (const type of EVENT_TYPES) {
    source.addEventListener(type, (message) => {
      try {
        onEvent(JSON.parse((message as MessageEvent<string>).data) as ServerEvent);
      } catch {
        // A malformed event is skipped; the next snapshot corrects the canvas.
      }
    });
  }
  return () => source.close();
}
