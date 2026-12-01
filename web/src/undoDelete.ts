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
 * Creates the deleted nodes again (each gets a new ID) and rewires the nodes that used them,
 * including wires between the deleted nodes themselves. Every input is patched once with all
 * of its restored wires, so two wires into one many-input do not overwrite each other.
 * Returns false when some dependent could not be rewired, for example because its computer is offline.
 */
export async function restoreDeleted(batch: Deleted[], state: State): Promise<boolean> {
  const key = (machine: string, id: string) => `${machine}
${id}`;
  const deletedKeys = new Set(batch.map((d) => key(d.machine, d.node.id)));
  // Wires to any deleted node are dropped here and put back below with the new IDs.
  const live = (refs: Ref[]) => refs.filter((r) => !deletedKeys.has(key(r.machine, r.node)));
  const created = new Map<string, GraphNode>();
  for (const { machine, node } of batch) {
    const inputs = Object.fromEntries(Object.entries(node.inputs).map(([port, refs]) => [port, live(refs)]));
    created.set(key(machine, node.id), await createNode(machine, { type: node.type, title: node.title, position: node.position, fields: node.fields, inputs }));
  }
  const targets = new Map<string, { machine: string; id: string; port: string; refs: Ref[] }>();
  let complete = true;
  for (const { machine, node, dependents } of batch) {
    const source = created.get(key(machine, node.id))!;
    for (const dependent of dependents) {
      const restored = created.get(key(dependent.machine, dependent.id));
      if (!restored && state.machines[dependent.machine]?.state !== "online") { complete = false; continue; }
      const id = restored?.id ?? dependent.id;
      const targetKey = `${key(dependent.machine, id)}
${dependent.port}`;
      let target = targets.get(targetKey);
      if (!target) {
        const current = restored ? restored.inputs[dependent.port] : state.nodes[dependent.machine]?.[dependent.id]?.inputs[dependent.port];
        target = { machine: dependent.machine, id, port: dependent.port, refs: live(current ?? []) };
        targets.set(targetKey, target);
      }
      target.refs = restoredInputs(target.refs, { machine, node: source.id, port: dependent.fromPort }, dependent.many);
    }
  }
  for (const { machine, id, port, refs } of targets.values()) {
    try {
      await patchNode(machine, id, { inputs: { [port]: refs } });
    } catch {
      complete = false;
    }
  }
  return complete;
}
