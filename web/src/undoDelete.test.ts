import { beforeEach, describe, expect, test, vi } from "vitest";
import type { GraphNode, NodeType } from "./api";
import { empty, type State } from "./graph";
import { createNode, patchNode } from "./api";
import { captureDeleted, restoreDeleted, restoredInputs } from "./undoDelete";

vi.mock("./api", () => ({ createNode: vi.fn(), patchNode: vi.fn() }));

const engineType: NodeType = { name: "e", title: "Engine", inputs: [{ name: "host", type: "host" }], outputs: [{ name: "llm", type: "llm" }], fields: [] };
const agentType: NodeType = { name: "a", title: "Agent", inputs: [{ name: "host", type: "host" }, { name: "llm", type: "llm", many: true }], outputs: [], fields: [] };

function node(id: string, type: string, inputs: GraphNode["inputs"] = {}): GraphNode {
  return { id, type, title: id, fields: { model: "m1" }, inputs: { host: [{ machine: "nA", node: "computer", port: "host" }], ...inputs }, position: { x: 1, y: 2 } };
}

const engine = node("en", "e");
const other = { machine: "nB", node: "x", port: "llm" };
const agent = node("ag", "a", { llm: [{ machine: "nA", node: "en", port: "llm" }, other] });
const state: State = {
  ...empty,
  nodes: { nA: { en: engine, ag: agent } },
  types: { nA: { e: engineType, a: agentType } },
};

describe("captureDeleted", () => {
  test("keeps the node and the wires other nodes take from it", () => {
    const captured = captureDeleted(state, "nA", "en");
    expect(captured?.node).toEqual(engine);
    expect(captured?.dependents).toEqual([{ machine: "nA", id: "ag", port: "llm", fromPort: "llm", many: true }]);
  });

  test("returns null for a node it does not know", () => {
    expect(captureDeleted(state, "nA", "gone")).toBeNull();
  });
});

describe("restoredInputs", () => {
  test("adds the recreated source to a many-input next to the wires it has now", () => {
    expect(restoredInputs([other], { machine: "nA", node: "new", port: "llm" }, true)).toEqual([other, { machine: "nA", node: "new", port: "llm" }]);
  });

  test("replaces a single input", () => {
    expect(restoredInputs([other], { machine: "nA", node: "new", port: "llm" }, false)).toEqual([{ machine: "nA", node: "new", port: "llm" }]);
  });

  test("does not add the same wire twice", () => {
    const ref = { machine: "nA", node: "new", port: "llm" };
    expect(restoredInputs([ref], ref, true)).toEqual([ref]);
  });
});

describe("restoreDeleted", () => {
  const online: State["machines"] = { nA: { id: "nA", name: "a", dnsName: "", os: "linux", state: "online", self: true, version: "", protocol: 1 } } as State["machines"];
  beforeEach(() => {
    vi.mocked(createNode).mockReset().mockImplementation(async (_machine, n) => ({ ...n, id: `new-${n.title}`, fields: n.fields ?? {}, inputs: n.inputs ?? {} }) as GraphNode);
    vi.mocked(patchNode).mockReset().mockResolvedValue({} as GraphNode);
  });

  test("patches a many-input once with every wire from the deleted node", async () => {
    const two = node("en2", "e2");
    const twoOut: NodeType = { ...engineType, name: "e2", outputs: [{ name: "a", type: "llm" }, { name: "b", type: "llm" }] };
    const user = node("ag", "a", { llm: [{ machine: "nA", node: "en2", port: "a" }, { machine: "nA", node: "en2", port: "b" }, other] });
    const s: State = { ...empty, machines: online, nodes: { nA: { en2: two, ag: user } }, types: { nA: { e2: twoOut, a: agentType } } };
    expect(await restoreDeleted([captureDeleted(s, "nA", "en2")!], s)).toBe(true);
    expect(patchNode).toHaveBeenCalledTimes(1);
    expect(patchNode).toHaveBeenCalledWith("nA", "ag", { inputs: { llm: [other, { machine: "nA", node: "new-en2", port: "a" }, { machine: "nA", node: "new-en2", port: "b" }] } });
  });

  test("rewires nodes deleted together to each other's new IDs", async () => {
    const s: State = { ...state, machines: online };
    const batch = [captureDeleted(s, "nA", "en")!, captureDeleted(s, "nA", "ag")!];
    expect(await restoreDeleted(batch, s)).toBe(true);
    // The agent is created without the wire to the old engine ID, then wired to the new one.
    expect(vi.mocked(createNode).mock.calls[1][1].inputs?.llm).toEqual([other]);
    expect(patchNode).toHaveBeenCalledWith("nA", "new-ag", { inputs: { llm: [other, { machine: "nA", node: "new-en", port: "llm" }] } });
  });
});
