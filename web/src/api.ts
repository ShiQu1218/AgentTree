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
  /** When an offline computer was last online (RFC 3339), if known. */
  lastSeen?: string;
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
  secretSet?: string[];
  inputs: Record<string, Ref[]>;
  position: Position;
}

export interface PortDef {
  name: string;
  /** A wire joins ports of equal type. */
  type: string;
  /** Inputs only: accepts more than one wire. */
  many?: boolean;
}

export interface FieldDef {
  name: string;
  widget: string;
  label?: string;
  default?: unknown;
  /** A list of strings, or {call: "<action>"} to ask the node. */
  options?: unknown;
  secret?: boolean;
  /** How to fill the field when the default does not work. */
  help?: string;
  /** Names a program to run; only that computer's own canvas may set it. */
  local?: boolean;
  /** Controls network exposure; only this computer's own canvas may set it, with no exception. */
  loopbackOnly?: boolean;
}

export interface NodeType {
  name: string;
  title: string;
  plugin?: string;
  inputs: PortDef[] | null;
  outputs: PortDef[] | null;
  fields: FieldDef[] | null;
  /** A built-in component that draws the node body instead of the field form. */
  face?: string;
}

export interface Offer {
  type: string;
  value: unknown;
}

export interface NodeState {
  outputs: Record<string, Offer>;
  status: { state: string; message?: string };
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

export const EVENT_TYPES = ["tailnet", "machines", "snapshot", "node", "node.deleted", "state", "types", "metrics"] as const;

export type NewNode = Pick<GraphNode, "type" | "title" | "position" | "inputs"> & { fields?: Record<string, unknown> };

/** Fields merge by name (null returns a field to its default). Inputs replace port by port ([] removes the wires). */
export type NodePatch = Partial<Pick<GraphNode, "title" | "position" | "fields" | "inputs">>;

/** An error whose message is safe to show to the person using the canvas. */
export class ApiError extends Error {
  /** The HTTP status, or 0 when the request never reached the server. */
  readonly status: number;
  /** The server's error code, which the interface translates when it knows it. */
  readonly code: string;
  constructor(message: string, status = 0, code = "") {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export interface PluginSource { url: string; commit: string }
export interface PluginInfo { name: string; version: string; types: string[]; source?: PluginSource; error?: string }

function pluginsPath(machine: string): string {
  return `/api/v1/m/${encodeURIComponent(machine)}/plugins`;
}

export function listPlugins(machine: string): Promise<PluginInfo[]> {
  return request("GET", pluginsPath(machine));
}

export function installPlugin(machine: string, source: PluginSource, replace = false): Promise<PluginInfo> {
  return request("POST", pluginsPath(machine), { ...source, replace });
}

export function uninstallPlugin(machine: string, name: string): Promise<void> {
  return request("DELETE", `${pluginsPath(machine)}/${encodeURIComponent(name)}`);
}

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
    const error = (payload as { error?: { code?: unknown; message?: unknown } } | null)?.error;
    throw new ApiError(typeof error?.message === "string" ? error.message : "", response.status, typeof error?.code === "string" ? error.code : "");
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

export function nodeLog(machine: string, id: string): Promise<{ lines: string[] }> {
  return request("GET", `${nodesPath(machine, id)}/log`);
}

/** Runs a named action of a node, such as listing the options of a select field. */
export function callNode<T>(machine: string, id: string, action: string, args?: unknown): Promise<T> {
  return request("POST", `${nodesPath(machine, id)}/call/${encodeURIComponent(action)}`, args);
}

export interface ScreenSettings {
  allowScreenView: boolean;
  allowScreenControl?: boolean;
  allowClipboard?: boolean;
}

export function screenSettings(allow?: boolean | Partial<ScreenSettings>): Promise<ScreenSettings> {
  const body = typeof allow === "boolean" ? { allowScreenView: allow } : allow;
  return request(body === undefined ? "GET" : "PATCH", "/api/v1/local/screen/settings", body);
}

/** Windows elevated mode: AgentTree runs with administrator rights so remote control reaches elevated windows. */
export interface ElevationStatus { supported: boolean; enabled: boolean; running: boolean }
export function elevation(enabled?: boolean): Promise<ElevationStatus> {
  return request(enabled === undefined ? "GET" : "POST", "/api/v1/local/elevation", enabled === undefined ? undefined : { enabled });
}

export interface AccessSettings { allowAccess: "on" | "folders" | "off"; folders: string[]; allowRemotePluginInstall: boolean }
export function accessSettings(machine: string, settings?: AccessSettings): Promise<AccessSettings> {
  return request(settings === undefined ? "GET" : "PATCH", settings === undefined ? `/api/v1/m/${encodeURIComponent(machine)}/access/settings` : "/api/v1/local/access/settings", settings);
}

/**
 * Opens the event stream. The browser reconnects by itself; each reconnect
 * starts with the machine list and a snapshot per machine.
 */
export function connect(onEvent: (event: ServerEvent) => void, onStatus: (connected: boolean) => void, onExpired: (expired: boolean) => void): () => void {
  const source = new EventSource("/api/v1/events");
  let generation = 0;
  source.onopen = () => { generation++; onStatus(true); onExpired(false); };
  source.onerror = () => {
    onStatus(false);
    const probe = ++generation;
    void fetch("/api/v1/machines").then((response) => {
      if (probe === generation) onExpired(response.status === 401);
    }).catch(() => undefined);
  };
  for (const type of EVENT_TYPES) {
    source.addEventListener(type, (message) => {
      try {
        onEvent(JSON.parse((message as MessageEvent<string>).data) as ServerEvent);
      } catch {
        // A malformed event is skipped; the next snapshot corrects the canvas.
      }
    });
  }
  return () => { generation++; source.close(); };
}

export function localInfo(): Promise<{ warnings?: string[]; loopback?: boolean; mobileUrl?: string }> {
 return request("GET", "/api/v1/local/info");
}

export interface Folder {
  path: string;
  parent: string | null;
  entries: { name: string; dir: boolean }[];
}

export function browseLocal(path: string): Promise<Folder> {
  return request("POST", "/api/v1/local/browse", { path });
}

export interface CloudflarePeer {
  machine: string;
  name: string;
  hostname: string;
  clientId: string;
}

export interface CloudflareConfig {
  teamDomain: string;
  audience: string;
  hostname: string;
  listen?: string;
  clientId: string;
  clientSecret: string;
  withoutTailscale: boolean;
  peers: CloudflarePeer[];
}

export interface CloudflareSettingsResponse {
  machine: string;
  name: string;
  configured: boolean;
  secretSet: boolean;
  error?: string;
  config?: CloudflareConfig;
}

export function getCloudflareSettings(): Promise<CloudflareSettingsResponse> {
  return request("GET", "/api/v1/local/cloudflare");
}

export function saveCloudflareSettings(enabled: boolean, config?: CloudflareConfig): Promise<CloudflareSettingsResponse> {
  return request("PUT", "/api/v1/local/cloudflare", enabled ? { enabled, config } : { enabled: false });
}
