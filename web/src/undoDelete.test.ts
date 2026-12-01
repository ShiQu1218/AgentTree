import { describe, expect, test } from "vitest";
import type { GraphNode, NodeType } from "./api";
import { empty, type State } from "./graph";
import { captureDeleted, restoredInputs } from "./undoDelete";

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
