import { describe, expect, test } from "vitest";
import type { GraphNode, Machine, ServerEvent } from "./api";
import { empty, formatBytes, modelUseCount, reduce, statusOffer, toFlow, type State } from "./graph";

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

test("model use counts only this engine's LLM wires across all machines", () => {
  const source: GraphNode = { id: "engine", type: "test.engine", title: "Engine", fields: {}, inputs: {}, position: { x: 0, y: 0 } };
  const target = (id: string, inputs: GraphNode["inputs"]): GraphNode => ({ ...source, id, inputs });
  const wire = { machine: "nB", node: "engine", port: "model" };
  const state = apply([
    ...twoMachines,
    { type: "snapshot", machine: "nB", data: { nodes: [source], types: [{ name: "test.engine", title: "Engine", inputs: [], outputs: [{ name: "model", type: "llm" }, { name: "status", type: "status" }], fields: [] }] } },
    { type: "node", machine: "nA", data: { node: target("remote", { llm: [wire, { ...wire, machine: "other" }, { ...wire, node: "other" }, { ...wire, port: "status" }] }) } },
    { type: "node", machine: "nB", data: { node: target("local", { llm: [wire] }) } },
  ]);
  expect(modelUseCount(state, "nB", "engine")).toBe(2);
  expect(modelUseCount(state, "missing", "engine")).toBe(0);
  expect(modelUseCount(state, "nB", "missing")).toBe(0);
});

test("screen view follows only a live, matching screen offer and validates remoteDesktop capability", () => {
  const view: GraphNode = { id: "view", type: "screen-view", title: "Screen", fields: {}, inputs: { screen: [{ machine: "nB", node: "computer", port: "screen" }] }, position: { x: 0, y: 0 } };
  const base = apply([...twoMachines, { type: "node", machine: "nA", data: { node: view } }]);
  const withOffer = (machine: string, supported: unknown, extra: Record<string, unknown> = {}) =>
    reduce(base, { type: "state", machine: "nB", data: { id: "computer", state: { outputs: { screen: { type: "screen", value: { machine, supported, ...extra } } }, status: { state: "ok" } } } });
  const screen = (state: State) => toFlow(state).nodes.find((n) => n.id === "nA/view")?.data.screen;
  expect(screen(withOffer("nB", true))).toEqual({ machine: "nB", supported: true });
  expect(screen(withOffer("nB", false))).toEqual({ machine: "nB", supported: false });
  expect(screen(withOffer("nB", true, { remoteDesktop: 1 }))).toEqual({ machine: "nB", supported: true, remoteDesktop: 1 });
  expect(screen(withOffer("nB", true, { remoteDesktop: 2 }))).toEqual({ machine: "nB", supported: true });
  expect(screen(withOffer("nB", true, { remoteDesktop: "1" }))).toEqual({ machine: "nB", supported: true });
  expect(screen(withOffer("nB", true, { remoteDesktop: true }))).toEqual({ machine: "nB", supported: true });
  expect(screen(withOffer("nB", true, { remoteDesktop: 0 }))).toEqual({ machine: "nB", supported: true });
  expect(screen(withOffer("nB", true, { remoteDesktop: 1, controlAllowed: true, arbitrary: "ignored" }))).toEqual({ machine: "nB", supported: true, remoteDesktop: 1 });
  expect(screen(withOffer("other", true))).toBeUndefined();
  expect(screen(withOffer("nB", "yes"))).toBeUndefined();
  expect(screen(base)).toBeUndefined();
  const offline = reduce(withOffer("nB", true, { remoteDesktop: 1 }), { type: "machines", data: [machine("nA"), machine("nB", { state: "offline" })] });
  expect(screen(offline)).toBeUndefined();
});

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
    expect(stub?.data.type?.face).toBe("computer");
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

const engineType = {
  name: "engine",
  title: "Engine",
  plugin: "test",
  inputs: [{ name: "host", type: "host" }],
  outputs: [{ name: "llm", type: "llm" }],
  fields: [{ name: "model", widget: "text" }],
};
const agentType = { name: "agent", title: "Agent", inputs: [{ name: "host", type: "host" }, { name: "model", type: "llm" }], outputs: [], fields: [] };

function hosted(machineId: string, id: string, type: string, inputs: GraphNode["inputs"] = {}): GraphNode {
  return { ...load(machineId, id), type, title: type, inputs: { ...load(machineId).inputs, ...inputs } };
}

const wired: ServerEvent[] = [
  { type: "machines", data: [machine("nA", { self: true }), machine("nB")] },
  { type: "snapshot", machine: "nA", data: { nodes: [computer(), hosted("nA", "ag", "agent", { model: [{ machine: "nB", node: "en", port: "llm" }] })], types: [agentType] } },
  {
    type: "snapshot",
    machine: "nB",
    data: {
      nodes: [computer(), hosted("nB", "en", "engine")],
      types: [engineType],
      states: { en: { outputs: { llm: { type: "llm", value: { model: "m1" } } }, status: { state: "ok" } }, junk: 5 },
    },
  },
];

describe("types and states", () => {
  test("terminal faces follow the wired session offer and lose it when its owner goes offline", () => {
    const state = apply([
      { type: "machines", data: [machine("nA", { self: true }), machine("nB")] },
      { type: "snapshot", machine: "nA", data: { nodes: [{ id: "term", type: "terminal", title: "Terminal", fields: {}, position: { x: 0, y: 0 }, inputs: { session: [{ machine: "nB", node: "agent", port: "session" }] } }] } },
      { type: "snapshot", machine: "nB", data: { nodes: [], states: { agent: { outputs: { session: { type: "session", value: { machine: "nB", sessionId: "abc" } } }, status: { state: "ok" } } } } },
    ]);
    const terminal = toFlow(state).nodes.find((n) => n.id === "nA/term")!;
    expect(terminal.data.session).toEqual({ machine: "nB", sessionId: "abc" });
    expect(terminal.data.type?.inputs).toEqual([{ name: "session", type: "session" }]);
    expect(terminal.style).toEqual({ width: 800, height: 560 });
    const offline = reduce(state, { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] });
    expect(toFlow(offline).nodes.find((n) => n.id === "nA/term")?.data.session).toBeUndefined();
  });
  test("each machine has its own types, and nodes carry theirs", () => {
    const state = apply(wired);
    const byId = Object.fromEntries(toFlow(state).nodes.map((n) => [n.id, n]));
    expect(byId["nB/en"].data.type?.title).toBe("Engine");
    expect(byId["nA/ag"].data.type?.title).toBe("Agent");
    expect(byId["nA/ag"].type).toBe("node");
  });

  test("a node whose plugin is missing has no type", () => {
    const state = apply([...wired, { type: "types", machine: "nB", data: { types: [] } }]);
    expect(toFlow(state).nodes.find((n) => n.id === "nB/en")?.data.type).toBeUndefined();
  });

  test("a machine that sent no types gets the built-in ones", () => {
    const { nodes } = toFlow(apply(twoMachines));
    expect(nodes.find((n) => n.id === "nB/aaaa")?.data.type?.face).toBe("load");
  });

  test("states arrive in snapshots and one by one, and leave with the node", () => {
    let state = apply(wired);
    expect(Object.keys(state.states.nB)).toEqual(["en"]);
    expect(toFlow(state).nodes.find((n) => n.id === "nB/en")?.data.state?.status.state).toBe("ok");
    state = reduce(state, { type: "state", machine: "nB", data: { id: "en", state: { outputs: {}, status: { state: "error", message: "no gpu" } } } });
    expect(toFlow(state).nodes.find((n) => n.id === "nB/en")?.data.state?.status.message).toBe("no gpu");
    state = reduce(state, { type: "node.deleted", machine: "nB", data: { id: "en" } });
    expect(state.states.nB.en).toBeUndefined();
  });

  test("an offline machine's states are dropped", () => {
    const state = apply([...wired, { type: "machines", data: [machine("nA", { self: true }), machine("nB", { state: "offline" })] }]);
    expect(state.states.nB).toBeUndefined();
    expect(toFlow(state).nodes.find((n) => n.id === "nB/en")?.data.state).toBeUndefined();
  });

  test("a wire is styled by its port type and can be removed, a host wire cannot", () => {
    const { edges } = toFlow(apply(wired));
    const wire = edges.find((e) => e.target === "nA/ag" && e.targetHandle === "model");
    expect(wire).toMatchObject({ source: "nB/en", sourceHandle: "llm", className: "wire-llm", deletable: true });
    expect(wire?.data).toEqual({ machine: "nA", node: "ag", port: "model", ref: { machine: "nB", node: "en", port: "llm" } });
    expect(edges.find((e) => e.target === "nA/ag" && e.targetHandle === "host")?.deletable).toBe(false);
  });

  test("only wires a person can change take keyboard focus, and they are named by their nodes", () => {
    const { edges } = toFlow(apply(wired));
    const wire = edges.find((e) => e.target === "nA/ag" && e.targetHandle === "model");
    const host = edges.find((e) => e.target === "nA/ag" && e.targetHandle === "host");
    // One host wire per node would otherwise come before every node in the Tab order.
    expect(host?.focusable).toBe(false);
    expect(wire?.focusable).toBe(true);
    expect(wire?.ariaLabel).toMatch(/→/);
    expect(wire?.ariaLabel).not.toContain("nB/en");
  });
});

describe("formatBytes", () => {
  test("uses MB below one gibibyte and GB above", () => {
    expect(formatBytes(536870912)).toBe("512 MB");
    expect(formatBytes(1610612736)).toBe("1.5 GB");
    expect(formatBytes(0)).toBe("0 MB");
  });
});


describe("statusOffer", () => {
  test("reads a status offer by type from this node only", () => {
    const data = toFlow(apply(wired)).nodes.find((n) => n.id === "nB/en")!.data;
    expect(statusOffer(data)).toBeUndefined();
    const value = { rows: [{ label: "Model", value: "m1" }], progress: 0.5 };
    data.state = { outputs: { llm: { type: "llm", value: "ignore" }, health: { type: "status", value } }, status: { state: "ok" } };
    expect(statusOffer(data)).toBe(value);
    expect(statusOffer({ ...data, state: undefined })).toBeUndefined();
  });
});

test("tailnet availability belongs to this computer and survives machine updates", () => {
 const down: ServerEvent = {type: "tailnet", machine: "nA", data: {available: false, reason: "signed out"}};
 const state = apply([...twoMachines, down, {type: "machines", data: [machine("nA", {self: true}), machine("nB")]}]);
 expect(state.tailnet).toEqual({available: false, reason: "signed out"});
 expect(reduce(state, {...down, machine: "nB", data: {available: true}})).toBe(state);
 expect(reduce(state, {...down, data: {available: true}}).tailnet?.available).toBe(true);
});
