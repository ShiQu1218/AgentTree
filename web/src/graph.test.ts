import { describe, expect, test } from "vitest";
import type { GraphNode, Machine, ServerEvent } from "./api";
import { empty, formatBytes, reduce, toFlow, type State } from "./graph";

function machine(id: string, over: Partial<Machine> = {}): Machine {
  return { id, name: `host-${id}`, dnsName: `${id}.example.ts.net`, os: "linux", state: "online", self: false, version: "test", protocol: 1, ...over };
}

function computer(): GraphNode {
  return { id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y: 0 } };
}

function load(machineId: string, id = "aaaa"): GraphNode {
  return { id, type: "load", title: "Load", fields: {}, inputs: { host: [{ machine: machineId, node: "computer", port: "host" }] }, position: { x: 300, y: 40 } };
}

function apply(events: ServerEvent[], from: State = empty): State {
  return events.reduce(reduce, from);
}

const twoMachines: ServerEvent[] = [
  { type: "machines", data: [machine("nA", { self: true }), machine("nB")] },
  { type: "snapshot", machine: "nA", data: { nodes: [computer()] } },
  { type: "snapshot", machine: "nB", data: { nodes: [computer(), load("nB")] } },
];

describe("reduce", () => {
  test("a snapshot replaces only that machine's nodes", () => {
    const state = apply([...twoMachines, { type: "snapshot", machine: "nB", data: { nodes: [computer()] } }]);
    expect(Object.keys(state.nodes.nB)).toEqual(["computer"]);
    expect(Object.keys(state.nodes.nA)).toEqual(["computer"]);
  });

  test("a node event adds or replaces one node", () => {
    const renamed = { ...load("nB"), title: "GPU box" };
    const state = apply([...twoMachines, { type: "node", machine: "nB", data: { node: renamed } }]);
    expect(state.nodes.nB.aaaa.title).toBe("GPU box");
    expect(Object.keys(state.nodes.nB)).toHaveLength(2);
  });

  test("a delete event removes one node", () => {
    const state = apply([...twoMachines, { type: "node.deleted", machine: "nB", data: { id: "aaaa" } }]);
    expect(Object.keys(state.nodes.nB)).toEqual(["computer"]);
  });

  test("a machine going offline keeps its nodes and drops its metrics", () => {
    const state = apply([
      ...twoMachines,
      { type: "metrics", machine: "nB", data: { cpuPercent: 5 } },
      { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] },
    ]);
    expect(Object.keys(state.nodes.nB)).toHaveLength(2);
    expect(state.metrics.nB).toBeUndefined();
  });

  test("a machine that is no longer listed loses its nodes", () => {
    const state = apply([...twoMachines, { type: "machines", data: [machine("nA", { self: true })] }]);
    expect(state.nodes.nB).toBeUndefined();
  });

  test("metrics are stored per machine", () => {
    const state = apply([...twoMachines, { type: "metrics", machine: "nB", data: { cpuPercent: 37 } }]);
    expect(state.metrics.nB.cpuPercent).toBe(37);
    expect(state.metrics.nA).toBeUndefined();
  });

  test("does not mutate its input", () => {
    const before = apply(twoMachines);
    const frozen = structuredClone(before);
    Object.freeze(before);
    Object.freeze(before.nodes);
    Object.freeze(before.nodes.nB);
    const after = reduce(before, { type: "node", machine: "nB", data: { node: load("nB", "bbbb") } });
    expect(after).not.toBe(before);
    expect(before).toEqual(frozen);
  });

  test("ignores events it does not understand", () => {
    const before = apply(twoMachines);
    expect(reduce(before, { type: "mystery", data: 1 })).toBe(before);
    expect(reduce(before, { type: "node", machine: "nB", data: null })).toBe(before);
    expect(reduce(before, { type: "snapshot", data: { nodes: [] } })).toBe(before);
  });
});

describe("toFlow", () => {
  test("a load node is wired from its computer", () => {
    const { nodes, edges } = toFlow(apply(twoMachines));
    expect(nodes.map((n) => n.id).sort()).toEqual(["nA/computer", "nB/aaaa", "nB/computer"]);
    expect(edges).toHaveLength(1);
    expect(edges[0]).toMatchObject({ source: "nB/computer", target: "nB/aaaa", sourceHandle: "host", targetHandle: "host" });
  });

  test("only removable nodes can be deleted", () => {
    const { nodes } = toFlow(apply(twoMachines));
    const byId = Object.fromEntries(nodes.map((n) => [n.id, n]));
    expect(byId["nB/computer"].deletable).toBe(false);
    expect(byId["nB/aaaa"].deletable).toBe(true);
  });

  test("nodes of an offline machine are locked", () => {
    const state = apply([...twoMachines, { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] }]);
    const offline = toFlow(state).nodes.filter((n) => n.id.startsWith("nB/"));
    expect(offline).toHaveLength(2);
    for (const n of offline) {
      expect(n.data.offline).toBe(true);
      expect(n.draggable).toBe(false);
      expect(n.deletable).toBe(false);
    }
  });

  test("machines sharing a name show their DNS names", () => {
    const state = apply([
      { type: "machines", data: [machine("nA", { self: true, name: "alpha" }), machine("nB", { name: "alpha" }), machine("nC", { name: "gamma" })] },
      { type: "snapshot", machine: "nA", data: { nodes: [computer()] } },
      { type: "snapshot", machine: "nB", data: { nodes: [computer()] } },
      { type: "snapshot", machine: "nC", data: { nodes: [computer()] } },
    ]);
    const byId = Object.fromEntries(toFlow(state).nodes.map((n) => [n.id, n]));
    expect(byId["nA/computer"].data.showDns).toBe(true);
    expect(byId["nB/computer"].data.showDns).toBe(true);
    expect(byId["nC/computer"].data.showDns).toBe(false);
  });

  test("an incompatible machine says which side must update", () => {
    const older = apply([
      { type: "machines", data: [machine("nA", { self: true, protocol: 2 }), machine("nB", { state: "incompatible", protocol: 1 })] },
      { type: "snapshot", machine: "nB", data: { nodes: [computer()] } },
    ]);
    expect(toFlow(older).nodes.find((n) => n.id === "nB/computer")?.data.update).toBe("that");
    const newer = apply([
      { type: "machines", data: [machine("nA", { self: true, protocol: 1 }), machine("nB", { state: "incompatible", protocol: 2 })] },
      { type: "snapshot", machine: "nB", data: { nodes: [computer()] } },
    ]);
    expect(toFlow(newer).nodes.find((n) => n.id === "nB/computer")?.data.update).toBe("this");
  });

  test("a machine with no known nodes still appears, so its notice has somewhere to show", () => {
    const state = apply([
      { type: "machines", data: [machine("nA", { self: true, protocol: 1 }), machine("nB", { state: "incompatible", protocol: 2, name: "beta" })] },
      { type: "snapshot", machine: "nA", data: { nodes: [computer()] } },
    ]);
    const stub = toFlow(state).nodes.find((n) => n.id === "nB/computer");
    expect(stub).toBeDefined();
    expect(stub?.type).toBe("computer");
    expect(stub?.data.node.title).toBe("beta");
    expect(stub?.data.update).toBe("this");
    expect(stub?.data.offline).toBe(true);
    expect(stub?.draggable).toBe(false);
    expect(stub?.deletable).toBe(false);
  });

  test("a load node carries its machine's metrics", () => {
    const state = apply([...twoMachines, { type: "metrics", machine: "nB", data: { cpuPercent: 37 } }]);
    const loadNode = toFlow(state).nodes.find((n) => n.id === "nB/aaaa");
    expect(loadNode?.data.metrics?.cpuPercent).toBe(37);
  });
});

describe("formatBytes", () => {
  test("uses MB below one gibibyte and GB above", () => {
    expect(formatBytes(536870912)).toBe("512 MB");
    expect(formatBytes(1610612736)).toBe("1.5 GB");
    expect(formatBytes(0)).toBe("0 MB");
  });
});
