import { createNode, patchNode, type GraphNode, type Ref } from "./api";
import { inputPort, typesOf, type State } from "./graph";

/** A wire another node took from the deleted one. */
export interface Dependent {
  machine: string;
  id: string;
  /** The dependent's input port. */
  port: string;
  /** The deleted node's output port it was wired to. */
  fromPort: string;
  many: boolean;
}

/** What is needed to bring a deleted node back. */
export interface Deleted {
  machine: string;
  node: GraphNode;
  dependents: Dependent[];
}

/** Records a node and the wires that start at it, before it is deleted. */
export function captureDeleted(state: State, machine: string, id: string): Deleted | null {
  const node = state.nodes[machine]?.[id];
  if (!node) return null;
  const dependents: Dependent[] = [];
  for (const [owner, owned] of Object.entries(state.nodes)) {
    for (const other of Object.values(owned)) {
      for (const [port, refs] of Object.entries(other.inputs)) {
        for (const ref of refs) {
          if (ref.machine !== machine || ref.node !== id) continue;
          const def = inputPort(typesOf(state, owner)[other.type], port);
          dependents.push({ machine: owner, id: other.id, port, fromPort: ref.port, many: def?.many ?? refs.length > 1 });
        }
      }
    }
  }
  return { machine, node, dependents };
}

/** A dependent's input after the deleted source comes back as ref. */
export function restoredInputs(current: Ref[], ref: Ref, many: boolean): Ref[] {
  if (!many) return [ref];
  const same = (r: Ref) => r.machine === ref.machine && r.node === ref.node && r.port === ref.port;
  return current.some(same) ? current : [...current, ref];
}

/**
 * Creates the node again (it gets a new ID) and rewires the nodes that used it.
 * Returns false when some dependent could not be rewired, for example because its computer is offline.
 */
export async function restoreDeleted(deleted: Deleted, state: State): Promise<boolean> {
  const { machine, node } = deleted;
  const created = await createNode(machine, { type: node.type, title: node.title, position: node.position, fields: node.fields, inputs: node.inputs });
  let complete = true;
  for (const dependent of deleted.dependents) {
    if (state.machines[dependent.machine]?.state !== "online") { complete = false; continue; }
    // A dependent on another computer still holds the wire to the old ID.
    const current = (state.nodes[dependent.machine]?.[dependent.id]?.inputs[dependent.port] ?? []).filter((r) => r.machine !== machine || r.node !== node.id);
    const ref: Ref = { machine, node: created.id, port: dependent.fromPort };
    try {
      await patchNode(dependent.machine, dependent.id, { inputs: { [dependent.port]: restoredInputs(current, ref, dependent.many) } });
    } catch {
      complete = false;
    }
  }
  return complete;
}
