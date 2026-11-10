// Pure state for the canvas: what the daemon reported, and how it maps to the graph library.

import type { Edge, Node } from "@xyflow/react";
import type { GraphNode, Machine, Metrics, ServerEvent } from "./api";

export interface State {
  machines: Record<string, Machine>;
  nodes: Record<string, Record<string, GraphNode>>;
  metrics: Record<string, Metrics>;
}

export const empty: State = { machines: {}, nodes: {}, metrics: {} };

export interface NodeData extends Record<string, unknown> {
  machine: Machine;
  node: GraphNode;
  offline: boolean;
  /** Computer nodes: show the DNS name because another computer has the same name. */
  showDns: boolean;
  /** Incompatible computers: which side has the older version. */
  update?: "this" | "that";
  /** Load nodes: the latest reading of the machine they run on. */
  metrics?: Metrics;
}

export type FlowNode = Node<NodeData>;
export type FlowEdge = Edge;

const GIBIBYTE = 1024 ** 3;
const MEBIBYTE = 1024 ** 2;
const STUB_SPACING = 160;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isNode(value: unknown): value is GraphNode {
  return isRecord(value) && typeof value.id === "string" && typeof value.type === "string" && isRecord(value.position);
}

function pick<T>(source: Record<string, T>, keep: (key: string) => boolean): Record<string, T> {
  return Object.fromEntries(Object.entries(source).filter(([key]) => keep(key)));
}

/** Applies one server event. Unknown or malformed events return the same state. */
export function reduce(state: State, event: ServerEvent): State {
  const { type, machine, data } = event;
  if (type === "machines") {
    if (!Array.isArray(data)) return state;
    const machines = Object.fromEntries((data as Machine[]).map((m) => [m.id, m]));
    return {
      machines,
      nodes: pick(state.nodes, (id) => id in machines),
      metrics: pick(state.metrics, (id) => machines[id]?.state === "online"),
    };
  }
  if (!machine || !isRecord(data)) return state;
  switch (type) {
    case "snapshot": {
      if (!Array.isArray(data.nodes)) return state;
      const nodes = Object.fromEntries(data.nodes.filter(isNode).map((n) => [n.id, n]));
      return { ...state, nodes: { ...state.nodes, [machine]: nodes } };
    }
    case "node": {
      if (!isNode(data.node)) return state;
      return { ...state, nodes: { ...state.nodes, [machine]: { ...state.nodes[machine], [data.node.id]: data.node } } };
    }
    case "node.deleted": {
      const id = data.id;
      if (typeof id !== "string") return state;
      return { ...state, nodes: { ...state.nodes, [machine]: pick(state.nodes[machine] ?? {}, (key) => key !== id) } };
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
    if (known.length === 0) {
      // No nodes are known for a machine on another version, or one that has not
      // sent them yet. Show a stand-in so the machine and its notice are visible.
      const stub: GraphNode = { id: "computer", type: "computer", title: machine.name, fields: {}, inputs: {}, position: { x: 0, y: index * STUB_SPACING } };
      const data: NodeData = { machine, node: stub, offline: true, showDns: (nameCount.get(machine.name) ?? 0) > 1 };
      if (machine.state === "incompatible" && self) {
        data.update = machine.protocol > self.protocol ? "this" : "that";
      }
      nodes.push({ id: flowId(machine.id, stub.id), type: "computer", position: stub.position, data, draggable: false, deletable: false, connectable: false, className: "offline" });
    }
    for (const node of known) {
      const id = flowId(machine.id, node.id);
      const isComputer = node.type === "computer";
      const data: NodeData = { machine, node, offline: !online, showDns: isComputer && (nameCount.get(machine.name) ?? 0) > 1 };
      if (isComputer && machine.state === "incompatible" && self) {
        data.update = machine.protocol > self.protocol ? "this" : "that";
      }
      if (node.type === "load") {
        data.metrics = state.metrics[machine.id];
      }
      nodes.push({
        id,
        type: node.type,
        position: node.position,
        data,
        draggable: online,
        deletable: online && !isComputer,
        connectable: online,
        className: online ? undefined : "offline",
      });
      for (const [port, refs] of Object.entries(node.inputs ?? {})) {
        for (const ref of refs) {
          edges.push({
            id: `${flowId(ref.machine, ref.node)}:${ref.port}>${id}:${port}`,
            source: flowId(ref.machine, ref.node),
            sourceHandle: ref.port,
            target: id,
            targetHandle: port,
            className: `wire-${port}`,
            deletable: false,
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
