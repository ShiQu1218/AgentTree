// Pure state for the canvas: what the daemon reported, and how it maps to the graph library.

import type { Edge, Node } from "@xyflow/react";
import type { GraphNode, Machine, Metrics, NodeState, NodeType, PortDef, Ref, ServerEvent } from "./api";

export interface State {
 tailnet?: { available: boolean; reason: string; cause?: string };
  machines: Record<string, Machine>;
  nodes: Record<string, Record<string, GraphNode>>;
  /** Node types by machine, then by name. Each machine has its own plugins. */
  types: Record<string, Record<string, NodeType>>;
  /** Live node states by machine, then by node ID. */
  states: Record<string, Record<string, NodeState>>;
  metrics: Record<string, Metrics>;
}

export const empty: State = { machines: {}, nodes: {}, types: {}, states: {}, metrics: {} };

/** Used for a machine whose types are not known, such as one cached by an older version. */
export const BUILTIN_TYPES: Record<string, NodeType> = {
  computer: { name: "computer", title: "Computer", face: "computer", inputs: [], outputs: [{ name: "host", type: "host" }, { name: "access", type: "access" }, { name: "screen", type: "screen" }], fields: [] },
  load: { name: "load", title: "Load", face: "load", inputs: [{ name: "host", type: "host" }], outputs: [], fields: [] },
  "screen-view": { name: "screen-view", title: "Screen view", face: "screen", inputs: [{ name: "screen", type: "screen" }], outputs: [], fields: [{ name: "enabled", widget: "toggle", label: "Enabled", default: true }] },
  workspace: { name: "workspace", title: "Workspace", inputs: [{ name: "host", type: "host" }], outputs: [{ name: "workspace", type: "workspace" }], fields: [{ name: "path", widget: "path", label: "Folder" }] },
  terminal: { name: "terminal", title: "Terminal", face: "terminal", inputs: [{ name: "session", type: "session" }], outputs: [], fields: [] },
  "llm-api": { name: "llm-api", title: "LLM API", face: "llm-api", inputs: [{ name: "host", type: "host" }, { name: "llm", type: "llm", many: true }], outputs: [], fields: [
    { name: "enabled", widget: "toggle", label: "Enabled", default: false, loopbackOnly: true },
    { name: "access", widget: "select", label: "Access", default: "tailnet", options: ["tailnet", "lan", "cloudflare", "local"], loopbackOnly: true },
    { name: "port", widget: "number", label: "Port", default: 7720, loopbackOnly: true },
    { name: "publicUrl", widget: "text", label: "Public URL", default: "", loopbackOnly: true },
    { name: "allowCors", widget: "toggle", label: "Allow CORS", default: false, loopbackOnly: true },
    { name: "defaultModel", widget: "text", label: "Default model", default: "" },
  ] },
  status: { name: "status", title: "Status view", face: "status", inputs: [{ name: "status", type: "status" }], outputs: [], fields: [] },
};

export function typesOf(state: State, machine: string): Record<string, NodeType> {
  return state.types[machine] ?? BUILTIN_TYPES;
}

export function inputPort(type: NodeType | undefined, name: string | null | undefined): PortDef | undefined {
  return type?.inputs?.find((p) => p.name === name);
}

export function outputPort(type: NodeType | undefined, name: string | null | undefined): PortDef | undefined {
  return type?.outputs?.find((p) => p.name === name);
}

/** What a wire needs to be removed again. */
export interface WireData extends Record<string, unknown> {
  machine: string;
  node: string;
  port: string;
  ref: Ref;
}

export interface ScreenOffer {
  machine: string;
  supported: boolean;
  remoteDesktop?: 1;
}

export interface NodeData extends Record<string, unknown> {
  machine: Machine;
  node: GraphNode;
  offline: boolean;
  /** Computers and hosted nodes: distinguish computers that share a name. */
  showDns: boolean;
  /** Incompatible computers: which side has the older version. */
  update?: "this" | "that";
  /** Load nodes: the latest reading of the machine they run on. */
  metrics?: Metrics;
  /** Missing when the node's plugin is not installed on its machine. */
  type?: NodeType;
  state?: NodeState;
  screen?: ScreenOffer;
  session?: unknown;
  statusInput?: unknown;
}

export type FlowNode = Node<NodeData>;
export type FlowEdge = Edge<WireData>;

/** Display fields read the node's own status offer, never its stored fields. */
export function statusOffer(data: NodeData): unknown {
  return Object.values(data.state?.outputs ?? {}).find((offer) => offer.type === "status")?.value;
}

/** Count wires, including dependents stored on other or offline machines. */
export function modelUseCount(state: State, machine: string, node: string): number {
  const source = state.nodes[machine]?.[node];
  const ports = source && typesOf(state, machine)[source.type]?.outputs?.filter((p) => p.type === "llm").map((p) => p.name);
  if (!ports?.length) return 0;
  let count = 0;
  for (const nodes of Object.values(state.nodes)) {
    for (const target of Object.values(nodes)) {
      for (const refs of Object.values(target.inputs)) {
        count += refs.filter((ref) => ref.machine === machine && ref.node === node && ports.includes(ref.port)).length;
      }
    }
  }
  return count;
}

const GIBIBYTE = 1024 ** 3;
const MEBIBYTE = 1024 ** 2;
const STUB_SPACING = 160;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isNode(value: unknown): value is GraphNode {
  return isRecord(value) && typeof value.id === "string" && typeof value.type === "string" && isRecord(value.position);
}

function isState(value: unknown): value is NodeState {
  return isRecord(value) && isRecord(value.outputs) && isRecord(value.status) && typeof value.status.state === "string";
}

function typesByName(list: unknown): Record<string, NodeType> | undefined {
  if (!Array.isArray(list)) return undefined;
  const valid = list.filter((t): t is NodeType => isRecord(t) && typeof t.name === "string" && typeof t.title === "string");
  return Object.fromEntries(valid.map((t) => [t.name, t]));
}

function set<T>(source: Record<string, T>, key: string, value: T | undefined): Record<string, T> {
  return value === undefined ? pick(source, (k) => k !== key) : { ...source, [key]: value };
}

function pick<T>(source: Record<string, T>, keep: (key: string) => boolean): Record<string, T> {
  return Object.fromEntries(Object.entries(source).filter(([key]) => keep(key)));
}

/** Applies one server event. Unknown or malformed events return the same state. */
export function reduce(state: State, event: ServerEvent): State {
  const { type, machine, data } = event;
  if (type === "tailnet") {
    if (!machine || !state.machines[machine]?.self || !isRecord(data) || typeof data.available !== "boolean") return state;
    return {...state, tailnet: {available: data.available, reason: typeof data.reason === "string" ? data.reason : "", cause: typeof data.cause === "string" ? data.cause : undefined}};
  }
  if (type === "machines") {
    if (!Array.isArray(data)) return state;
    const machines = Object.fromEntries((data as Machine[]).map((m) => [m.id, m]));
    return {
      ...state,
      machines,
      nodes: pick(state.nodes, (id) => id in machines),
      types: pick(state.types, (id) => id in machines),
      // An unreachable machine's last states say nothing about now.
      states: pick(state.states, (id) => machines[id]?.state === "online"),
      metrics: pick(state.metrics, (id) => machines[id]?.state === "online"),
    };
  }
  if (!machine || !isRecord(data)) return state;
  switch (type) {
    case "snapshot": {
      if (!Array.isArray(data.nodes)) return state;
      const nodes = Object.fromEntries(data.nodes.filter(isNode).map((n) => [n.id, n]));
      const states = isRecord(data.states) ? pick(data.states, (id) => isState((data.states as Record<string, unknown>)[id])) : {};
      return {
        ...state,
        nodes: { ...state.nodes, [machine]: nodes },
        types: set(state.types, machine, typesByName(data.types)),
        states: { ...state.states, [machine]: states as Record<string, NodeState> },
      };
    }
    case "types":
      return { ...state, types: set(state.types, machine, typesByName(data.types)) };
    case "state": {
      if (typeof data.id !== "string" || !isState(data.state)) return state;
      return { ...state, states: { ...state.states, [machine]: { ...state.states[machine], [data.id]: data.state } } };
    }
    case "node": {
      if (!isNode(data.node)) return state;
      return { ...state, nodes: { ...state.nodes, [machine]: { ...state.nodes[machine], [data.node.id]: data.node } } };
    }
    case "node.deleted": {
      const id = data.id;
      if (typeof id !== "string") return state;
      return {
        ...state,
        nodes: { ...state.nodes, [machine]: pick(state.nodes[machine] ?? {}, (key) => key !== id) },
        states: { ...state.states, [machine]: pick(state.states[machine] ?? {}, (key) => key !== id) },
      };
    }
    case "metrics":
      return { ...state, metrics: { ...state.metrics, [machine]: data as unknown as Metrics } };
    default:
      return state;
  }
}

export function flowId(machine: string, node: string): string {
  return `${machine}/${node}`;
}

/** Maps the reported state to graph nodes and wires. */
export function toFlow(state: State): { nodes: FlowNode[]; edges: FlowEdge[] } {
  const machines = Object.values(state.machines);
  const self = machines.find((m) => m.self);
  const nameCount = new Map<string, number>();
  for (const m of machines) {
    nameCount.set(m.name, (nameCount.get(m.name) ?? 0) + 1);
  }

  const nodes: FlowNode[] = [];
  const edges: FlowEdge[] = [];
  machines.forEach((machine, index) => {
    const online = machine.state === "online";
    const known = Object.values(state.nodes[machine.id] ?? {});
    const types = typesOf(state, machine.id);
    if (known.length === 0) {
      // No nodes are known for a machine on another version, or one that has not
      // sent them yet. Show a stand-in so the machine and its notice are visible.
      const stub: GraphNode = { id: "computer", type: "computer", title: machine.name, fields: {}, inputs: {}, position: { x: 0, y: index * STUB_SPACING } };
      const data: NodeData = { machine, node: stub, offline: true, showDns: (nameCount.get(machine.name) ?? 0) > 1, type: BUILTIN_TYPES.computer };
      if (machine.state === "incompatible" && self) {
        data.update = machine.protocol > self.protocol ? "this" : "that";
      }
      nodes.push({ id: flowId(machine.id, stub.id), type: "node", position: stub.position, data, draggable: false, deletable: false, connectable: false, className: "offline" });
    }
    for (const node of known) {
      const id = flowId(machine.id, node.id);
      const isComputer = node.type === "computer";
      const type = types[node.type];
      const data: NodeData = { machine, node, offline: !online, showDns: (isComputer || !!node.inputs.host?.length) && (nameCount.get(machine.name) ?? 0) > 1, type };
      if (online) {
        data.state = state.states[machine.id]?.[node.id];
        if (type?.face === "status") {
          const ref = node.inputs.status?.[0];
          const offer = ref && state.machines[ref.machine]?.state === "online" ? state.states[ref.machine]?.[ref.node]?.outputs[ref.port] : undefined;
          if (offer?.type === "status") data.statusInput = offer.value;
        }
        if (node.type === "screen-view") {
          const ref = node.inputs.screen?.[0];
          const offer = ref && state.machines[ref.machine]?.state === "online" ? state.states[ref.machine]?.[ref.node]?.outputs[ref.port] : undefined;
          if (offer?.type === "screen" && isRecord(offer.value) && offer.value.machine === ref?.machine && typeof offer.value.supported === "boolean") {
            data.screen = {
              machine: ref.machine,
              supported: offer.value.supported,
              ...(offer.value.remoteDesktop === 1 ? { remoteDesktop: 1 } : {}),
            };
          }
        }
      }
      if (isComputer && machine.state === "incompatible" && self) {
        data.update = machine.protocol > self.protocol ? "this" : "that";
      }
      if (node.type === "load") {
        data.metrics = state.metrics[machine.id];
      }
      if (type?.face === "terminal") {
        const ref = node.inputs.session?.[0];
        const offer = ref && state.states[ref.machine]?.[ref.node]?.outputs[ref.port];
        if (online && offer?.type === "session") data.session = offer.value;
      }
      nodes.push({
        id,
        type: "node",
        ...(type?.face === "terminal" ? { style: { width: 640, height: 360 } } : {}),
        position: node.position,
        data,
        draggable: online,
        deletable: online && !isComputer,
        connectable: online,
        className: online ? undefined : "offline",
      });
      for (const [port, refs] of Object.entries(node.inputs ?? {})) {
        const portType = inputPort(type, port)?.type ?? port;
        for (const ref of refs) {
          edges.push({
            id: `${flowId(ref.machine, ref.node)}:${ref.port}>${id}:${port}`,
            source: flowId(ref.machine, ref.node),
            sourceHandle: ref.port,
            target: id,
            targetHandle: port,
            className: `wire-${portType}`,
            // Wires are thin; a wider invisible band makes them easy to click.
            interactionWidth: 24,
            // A host wire is where the node lives; it goes only when the node does.
            deletable: online && portType !== "host",
            // Nothing can be done to a host wire, and each node has one: keep them out of the Tab order.
            focusable: online && portType !== "host",
            ariaLabel: `${state.nodes[ref.machine]?.[ref.node]?.title ?? ref.node} → ${node.title}: ${port}`,
            // Either end can be dragged to another port, or off onto the canvas to remove the wire.
            reconnectable: online && portType !== "host",
            data: { machine: machine.id, node: node.id, port, ref },
          });
        }
      }
    }
  });
  return { nodes, edges };
}

export function formatBytes(bytes: number): string {
  return bytes < GIBIBYTE ? `${Math.round(bytes / MEBIBYTE)} MB` : `${(bytes / GIBIBYTE).toFixed(1)} GB`;
}
