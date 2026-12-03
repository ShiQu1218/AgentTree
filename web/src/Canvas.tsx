import {
  applyNodeChanges,
  Background,
  Controls,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  type Connection,
  type Edge,
  type EdgeChange,
  type FinalConnectionState,
  type HandleType,
  type NodeChange,
} from "@xyflow/react";
import { useCallback, useEffect, useMemo, useLayoutEffect, useReducer, useRef, useState, type MouseEvent as ReactMouseEvent } from "react";
import { ApiError, callNode, connect, createNode, deleteNode, localInfo, patchNode, type GraphNode, type NodeType, type Position, type Ref } from "./api";
import { AddComputer } from "./AddComputer";
import { Brand } from "./Brand";
import { CanvasHelp } from "./CanvasHelp";
import { ConnectionSettings } from "./ConnectionSettings";
import { filterGroups, nextQuery } from "./menuFilter";
import { LanguageSwitch } from "./LanguageSwitch";
import { NodeSwitcher } from "./NodeSwitcher";
import { setViewer, useViewer } from "./viewer";
import { captureDeleted, restoreDeleted, type Deleted } from "./undoDelete";
import { BUILTIN_TYPES, empty, inputPort, modelUseCount, outputPort, reduce, toFlow, typesOf, type FlowEdge, type FlowNode, type State } from "./graph";
import { text } from "./i18n";
import { PluginControls } from "./Plugins";
import { NodeView } from "./nodes/NodeView";
import { agentStopped } from "./nodes/terminalSession";
import { ActionsContext, type Actions } from "./nodes/Title";

const nodeTypes = { node: NodeView };

interface MenuItem {
  key: string;
  label: string;
  run: () => void;
}

interface MenuGroup {
  key: string;
  /** Shown above the items when the menu holds more than one computer. */
  label?: string;
  items: MenuItem[];
}

/** The canvas menu: after a wire is dropped on empty canvas, or on a right-click of the canvas or a node. */
interface CanvasMenu {
  label: string;
  screen: Position;
  groups: MenuGroup[];
  /** Shown instead of items when there are none. */
  empty?: string;
  /** Shown above the items, to explain them. */
  note?: string;
}

/** The output a new node is wired to when it is added from a dropped wire. */
interface WiredFrom {
  ref: Ref;
  portType: string;
}

/** Where a dragged wire was let go: the node under it, or the empty canvas. */
function dropPoint(event: MouseEvent | TouchEvent, find: (id: string | null) => FlowNode | undefined): { screen: Position; dropped?: FlowNode; onPane: boolean } {
  const point = "changedTouches" in event ? event.changedTouches[0] : event;
  const screen = { x: point.clientX, y: point.clientY };
  // A touch ends on the element it started on, so look up what lies under the finger instead.
  const under = document.elementFromPoint(screen.x, screen.y);
  const dropped = find(under?.closest(".react-flow__node")?.getAttribute("data-id") ?? null);
  return { screen, dropped, onPane: Boolean(under?.classList.contains("react-flow__pane")) };
}

function byTitle(a: NodeType, b: NodeType): number {
  return a.title.localeCompare(b.title);
}

function nodeKey(machine: string, node: string): string {
  return `${machine}/${node}`;
}

function hostRef(machine: string): Ref {
  return { machine, node: "computer", port: "host" };
}

function pickAgentType(types: Record<string, NodeType>): NodeType | undefined {
  const candidates = Object.values(types).filter((t) => t.face === "agent").sort((a, b) => a.title.localeCompare(b.title));
  return candidates.find((t) => t.name === "claude-code.agent") ?? candidates[0];
}

/** LLM outputs of the preferred machine, or else of the first other online machine that has any. */
function collectLLMRefs(state: State, preferredMachine: string): Ref[] {
  const order = [preferredMachine, ...Object.keys(state.machines).filter((id) => id !== preferredMachine)];
  for (const owner of order) {
    if (state.machines[owner]?.state !== "online") continue;
    const ownerTypes = typesOf(state, owner);
    const refs: Ref[] = [];
    for (const node of Object.values(state.nodes[owner] ?? {})) {
      const llmOut = ownerTypes[node.type]?.outputs?.find((p) => p.type === "llm");
      if (llmOut) refs.push({ machine: owner, node: node.id, port: llmOut.name });
    }
    if (refs.length) return refs;
  }
  return [];
}

/** Something just removed, and how to put it back. */
interface Undo {
  message: string;
  run: () => Promise<void>;
}

/** How long a removal can be undone. */
const UNDO_MS = 10_000;

/** A plain instruction for a known cause; otherwise Tailscale's own words. */
function tailnetMessage(tailnet: { reason: string; cause?: string }): string {
  const byCause: Record<string, string> = {
    "not-installed": text.tailscaleNotInstalled,
    stopped: text.tailscaleStopped,
    "signed-out": text.tailscaleSignedOut,
    starting: text.tailscaleStarting,
  };
  return (tailnet.cause && byCause[tailnet.cause]) || `${text.tailnetDown} ${tailnet.reason}`;
}

function sameRef(a: Ref, b: Ref): boolean {
  return a.machine === b.machine && a.node === b.node && a.port === b.port;
}

/** Takes the server's nodes but keeps what only the browser knows: size, selection, a drag in progress. */
function merge(previous: FlowNode[], next: FlowNode[]): FlowNode[] {
  const known = new Map(previous.map((n) => [n.id, n]));
  return next.map((n) => {
    const old = known.get(n.id);
    return old ? { ...old, ...n, position: old.dragging ? old.position : n.position } : n;
  });
}

function Graph() {
  const [state, dispatch] = useReducer(reduce, empty);
  const [connected, setConnected] = useState(true);
  const [expired, setExpired] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [nodes, setNodes] = useState<FlowNode[]>([]);
  const [selectedWires, setSelectedWires] = useState<ReadonlySet<string>>(new Set());
  const [menu, setMenu] = useState<CanvasMenu | null>(null);
  // Typed while the menu is open, to narrow a long list of node types.
  // The filter box shows the draft; the menu narrows only on committed text, not on an IME composition in progress.
  const [menuDraft, setMenuDraft] = useState("");
  const [menuQuery, setMenuQuery] = useState("");
  useEffect(() => {
    setMenuDraft("");
    setMenuQuery("");
  }, [menu]);
  const menuInput = useRef<HTMLInputElement>(null);
  // Nodes this browser deleted, so a late reply to an earlier change cannot bring them back.
  const deletedNodes = useRef(new Set<string>());
  // The last removal, offered for undo for a short while.
  const [undoable, setUndoable] = useState<Undo | null>(null);
  // Undo runs after later events; it reads the canvas as it is then, not as it was.
  const latest = useRef(state);
  useLayoutEffect(() => { latest.current = state; }, [state]);
  const menuElement = useRef<HTMLDivElement>(null);

  // Keep the menu inside the window when it opens near an edge.
  useLayoutEffect(() => {
    const el = menuElement.current;
    if (!menu || !el) return;
    const margin = 8;
    const { width, height } = el.getBoundingClientRect();
    el.style.left = `${Math.max(margin, Math.min(menu.screen.x, window.innerWidth - width - margin))}px`;
    el.style.top = `${Math.max(margin, Math.min(menu.screen.y, window.innerHeight - height - margin))}px`;
  }, [menu]);
  // Bumped after a failed request so the canvas returns to what the server last reported.
  const [resync, bumpResync] = useReducer((n: number) => n + 1, 0);
  const { screenToFlowPosition } = useReactFlow();
  const viewer = useViewer();

  useEffect(() => connect(dispatch, setConnected, setExpired), []);

  // Asked again on every reconnect until the daemon answers: until then host controls stay hidden.
  const [infoRead, setInfoRead] = useState(false);
  useEffect(() => {
    if (!connected || infoRead) return;
    let active = true;
    void localInfo().then((info) => {
      if (!active) return;
      setViewer(info);
      setInfoRead(true);
      if (info.warnings?.length) setError(info.warnings.join("\n"));
    }).catch(() => undefined);
    return () => { active = false; };
  }, [connected, infoRead]);

  const flow = useMemo(() => toFlow(state), [state]);
  useEffect(() => setNodes((previous) => merge(previous, flow.nodes)), [flow, resync]);
  const edges = useMemo(() => flow.edges.map((e) => (selectedWires.has(e.id) ? { ...e, selected: true } : e)), [flow.edges, selectedWires]);

  const fail = useCallback((reason: unknown) => {
    setError(reason instanceof ApiError && reason.message ? reason.message : text.requestFailed);
    bumpResync();
  }, []);

  /** Sends a change to the node's owner and shows the result without waiting for the event stream. */
  const patch = useCallback(
    (machine: string, node: string, change: Parameters<typeof patchNode>[2]) => {
      patchNode(machine, node, change)
        .then((updated) => {
          if (!deletedNodes.current.has(nodeKey(machine, node))) dispatch({ type: "node", machine, data: { node: updated } });
        })
        .catch(fail);
    },
    [fail],
  );

  /** Deletes nodes and drops them from the canvas at once, instead of waiting for the event stream. */
  const removeNodes = useCallback(
    (deleted: FlowNode[]) => {
      // React Flow removes a node's wires just before the node; their undo would only
      // race this one, which brings the wires back itself.
      setUndoable(null);
      const removals = deleted.map(({ data }) => {
        const machine = data.machine.id;
        const id = data.node.id;
        const key = nodeKey(machine, id);
        const captured = captureDeleted(state, machine, id);
        const forget = () => dispatch({ type: "node.deleted", machine, data: { id } });
        deletedNodes.current.add(key);
        return deleteNode(machine, id)
          .then(() => { forget(); return captured; })
          .catch((reason: unknown) => {
            // Already gone on its owner: the canvas only missed that news.
            if (reason instanceof ApiError && reason.status === 404) { forget(); return null; }
            deletedNodes.current.delete(key);
            fail(reason);
            return null;
          });
      });
      void Promise.all(removals).then((done) => {
        const restorable = done.filter((d): d is Deleted => d !== null);
        if (restorable.length === 0) return;
        setUndoable({
          message: restorable.length === 1 ? text.nodeDeleted : text.nodesDeleted,
          run: async () => {
            const complete = await restoreDeleted(restorable, latest.current);
            if (!complete) setError(text.undoIncomplete);
            else if (restorable.some((d) => d.node.secretSet?.length)) setError(text.undoSecrets);
          },
        });
      });
    },
    [fail, state],
  );

  const undoDelete = useCallback(() => {
    if (!undoable) return;
    setUndoable(null);
    undoable.run().catch(fail);
  }, [fail, undoable]);

  // Its own effect: undoDelete changes with every state update, which must not restart the timer.
  useEffect(() => {
    if (!undoable) return;
    const timer = setTimeout(() => setUndoable(null), UNDO_MS);
    return () => clearTimeout(timer);
  }, [undoable]);

  // A layout effect, so Ctrl+Z works as soon as the bar is on screen.
  useLayoutEffect(() => {
    if (!undoable) return;
    const undoKey = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== "z" || !(event.ctrlKey || event.metaKey) || event.shiftKey) return;
      if (event.target instanceof Element && event.target.closest("input, select, textarea, [contenteditable=true], .xterm")) return;
      event.preventDefault();
      undoDelete();
    };
    document.addEventListener("keydown", undoKey);
    return () => document.removeEventListener("keydown", undoKey);
  }, [undoable, undoDelete]);

  const createAt = useCallback(
    (machine: string, type: NodeType, flowPosition: Position, from?: WiredFrom, onCreated?: (created: GraphNode) => void) => {
      setMenu(null);
      const inputs: Record<string, Ref[]> = {};
      if (inputPort(type, "host")) inputs.host = [hostRef(machine)];
      const wired = from && from.portType !== "host" ? type.inputs?.find((p) => p.type === from.portType) : undefined;
      if (from && wired) inputs[wired.name] = [from.ref];
      const position = { x: Math.round(flowPosition.x), y: Math.round(flowPosition.y) };
      createNode(machine, { type: type.name, title: titleOf(type), position, inputs })
        .then((created) => {
          dispatch({ type: "node", machine, data: { node: created } });
          onCreated?.(created);
        })
        .catch(fail);
    },
    [fail],
  );

  const actions = useMemo<Actions>(
    () => ({
      rename: (machine, node, title) => patch(machine, node, { title }),
      setField: (machine, node, name, value) => {
        if (name === "model") {
          const current = state.nodes[machine]?.[node];
          const fallback = current && typesOf(state, machine)[current.type]?.fields?.find((f) => f.name === name)?.default;
          const users = modelUseCount(state, machine, node);
          if (users && (current?.fields[name] ?? fallback) !== (value ?? fallback) && !window.confirm(text.confirmModelChange.replace("{count}", String(users)))) {
            bumpResync();
            return;
          }
        }
        patch(machine, node, { fields: { [name]: value } });
      },
      addFromOutput: (from, screen) => {
        const source = nodes.find((n) => n.data.machine.id === from.machine && n.data.node.id === from.node);
        const port = outputPort(source?.data.type, from.port);
        if (!port || source?.data.offline) return;
        const flowPosition = screenToFlowPosition(screen);
        const items = Object.values(typesOf(state, from.machine))
          .filter((t) => t.name !== "computer" && t.inputs?.some((p) => p.type === port.type))
          .sort(byTitle)
          .map((t) => ({ key: t.name, label: titleOf(t), run: () => createAt(from.machine, t, flowPosition, { ref: from, portType: port.type }) }));
        setMenu({ label: port.type === "host" ? text.addMenu : text.addNode, screen, groups: [{ key: from.machine, items }], empty: text.noCompatibleNodes });
      },
      canQuickSetupAgent: (machine) => state.machines[machine]?.state === "online" && Boolean(pickAgentType(typesOf(state, machine))),
      quickSetupAgent: async (machine) => {
        if (state.machines[machine]?.state !== "online") return;
        const machineTypes = typesOf(state, machine);
        const agentType = pickAgentType(machineTypes);
        if (!agentType) return;
        try {
          const owned = Object.values(state.nodes[machine] ?? {});
          const base = state.nodes[machine]?.computer?.position ?? { x: 0, y: 0 };
          const y = Math.round(base.y + Math.max(0, owned.filter((n) => n.id !== "computer").length) * 180);
          const wsType = machineTypes.workspace ?? BUILTIN_TYPES.workspace;
          let workspace = owned.find((n) => n.type === "workspace");
          if (!workspace && wsType) {
            workspace = await createNode(machine, {
              type: wsType.name,
              title: titleOf(wsType),
              position: { x: Math.round(base.x + 340), y },
              inputs: inputPort(wsType, "host") ? { host: [hostRef(machine)] } : {},
            });
            dispatch({ type: "node", machine, data: { node: workspace } });
          }
          const inputs: Record<string, Ref[]> = {};
          const hostIn = agentType.inputs?.find((p) => p.type === "host");
          if (hostIn) inputs[hostIn.name] = [hostRef(machine)];
          const wsIn = agentType.inputs?.find((p) => p.type === "workspace");
          const wsOut = wsType?.outputs?.find((p) => p.type === "workspace");
          if (wsIn && workspace && wsOut) inputs[wsIn.name] = [{ machine, node: workspace.id, port: wsOut.name }];
          const llmIn = agentType.inputs?.find((p) => p.type === "llm");
          if (llmIn) {
            const llmRefs = collectLLMRefs(state, machine);
            if (llmRefs.length) inputs[llmIn.name] = llmIn.many ? llmRefs : [llmRefs[0]];
          }
          const createdAgent = await createNode(machine, {
            type: agentType.name,
            title: titleOf(agentType),
            position: { x: Math.round(base.x + 680), y },
            inputs,
          });
          dispatch({ type: "node", machine, data: { node: createdAgent } });

          const terminalType = machineTypes.terminal ?? BUILTIN_TYPES.terminal;
          const sessionOut = agentType.outputs?.find((p) => p.type === "session");
          const sessionIn = terminalType.inputs?.find((p) => p.type === "session");
          if (sessionOut && sessionIn) {
            const termInputs: Record<string, Ref[]> = { [sessionIn.name]: [{ machine, node: createdAgent.id, port: sessionOut.name }] };
            if (inputPort(terminalType, "host")) termInputs.host = [hostRef(machine)];
            const createdTerminal = await createNode(machine, {
              type: terminalType.name,
              title: titleOf(terminalType),
              position: { x: Math.round(base.x + 1040), y },
              inputs: termInputs,
            });
            dispatch({ type: "node", machine, data: { node: createdTerminal } });
          }
        } catch (reason) {
          fail(reason);
        }
      },
      openAgentTerminal: async (machine, agentId) => {
        if (state.machines[machine]?.state !== "online") return;
        const agentNode = state.nodes[machine]?.[agentId];
        if (!agentNode) return;
        const machineTypes = typesOf(state, machine);
        const agentType = machineTypes[agentNode.type];
        const sessionOut = agentType?.outputs?.find((p) => p.type === "session");
        const sessionPort = sessionOut?.name ?? "session";
        const targetRef: Ref = { machine, node: agentId, port: sessionPort };

        const existingTerminal = Object.values(state.nodes).some((owned) =>
          Object.values(owned).some(
            (n) => n.type === "terminal" && Object.values(n.inputs).some((refs) => refs.some((r) => sameRef(r, targetRef))),
          ),
        );
        // Without a session output there is nothing a terminal could attach to.
        if (sessionOut && !existingTerminal) {
          const terminalType = machineTypes.terminal ?? BUILTIN_TYPES.terminal;
          const sessionIn = terminalType.inputs?.find((p) => p.type === "session");
          if (sessionIn) {
            const termInputs: Record<string, Ref[]> = { [sessionIn.name]: [targetRef] };
            if (inputPort(terminalType, "host")) termInputs.host = [hostRef(machine)];
            const created = await createNode(machine, {
              type: terminalType.name,
              title: titleOf(terminalType),
              position: { x: Math.round(agentNode.position.x + 360), y: Math.round(agentNode.position.y) },
              inputs: termInputs,
            });
            dispatch({ type: "node", machine, data: { node: created } });
          }
        }

        const agentState = state.states[machine]?.[agentId];
        const sessionValue = agentState?.outputs?.[sessionPort]?.value;
        if (agentStopped(sessionValue, agentState?.status) && agentState?.status.state !== "starting") {
          await callNode(machine, agentId, "start");
        }
      },
    }),
    [patch, nodes, state, screenToFlowPosition, fail, createAt],
  );

  const onNodesChange = useCallback((changes: NodeChange<FlowNode>[]) => setNodes((current) => applyNodeChanges(changes, current)), []);

  // Wires come from the server; the only thing the browser adds is which are selected.
  const onEdgesChange = useCallback((changes: EdgeChange<FlowEdge>[]) => {
    setSelectedWires((current) => {
      const next = new Set(current);
      for (const change of changes) {
        if (change.type !== "select") continue;
        if (change.selected) next.add(change.id);
        else next.delete(change.id);
      }
      return next;
    });
  }, []);

  const onNodeDragStop = useCallback(
    (_: unknown, dragged: FlowNode) => {
      const { machine, node } = dragged.data;
      const position = { x: Math.round(dragged.position.x), y: Math.round(dragged.position.y) };
      if (position.x === node.position.x && position.y === node.position.y) return;
      // Show the new place at once; put the node back if the owner refuses it.
      dispatch({ type: "node", machine: machine.id, data: { node: { ...node, position } } });
      patchNode(machine.id, node.id, { position }).catch((reason: unknown) => {
        dispatch({ type: "node", machine: machine.id, data: { node } });
        fail(reason);
      });
    },
    [fail],
  );

  /** Right-click on empty canvas: every node type each online computer can host, placed where the click was. */
  const onPaneContextMenu = useCallback(
    (event: MouseEvent | ReactMouseEvent) => {
      event.preventDefault();
      const screen = { x: event.clientX, y: event.clientY };
      const flowPosition = screenToFlowPosition(screen);
      const online = Object.values(state.machines)
        .filter((m) => m.state === "online")
        .sort((a, b) => Number(b.self) - Number(a.self) || a.name.localeCompare(b.name));
      const groups = online
        .map((m) => ({
          key: m.id,
          label: online.length > 1 ? (m.self ? `${m.name} (${text.thisComputer})` : m.name) : undefined,
          items: Object.values(typesOf(state, m.id))
            .filter((t) => t.name !== "computer")
            .sort(byTitle)
            .map((t) => ({ key: nodeKey(m.id, t.name), label: titleOf(t), run: () => createAt(m.id, t, flowPosition) })),
        }))
        .filter((g) => g.items.length > 0);
      setMenu({ label: text.addNode, screen, groups, empty: text.noNodeTypes });
    },
    [state, screenToFlowPosition, createAt],
  );

  /** Right-click on a node: add from a computer, or delete any other node. */
  const onNodeContextMenu = useCallback(
    (event: ReactMouseEvent, node: FlowNode) => {
      event.preventDefault();
      const screen = { x: event.clientX, y: event.clientY };
      const { machine, type, offline } = node.data;
      if (offline) return;
      const items: MenuItem[] = [];
      const hostPort = type?.outputs?.find((p) => p.type === "host")?.name;
      if (hostPort) {
        items.push({ key: "add", label: text.quickAdd, run: () => actions.addFromOutput({ machine: machine.id, node: node.data.node.id, port: hostPort }, screen) });
      }
      if (node.deletable !== false) {
        items.push({ key: "delete", label: text.deleteNode, run: () => { setMenu(null); removeNodes([node]); } });
      }
      if (items.length) setMenu({ label: node.data.node.title, screen, groups: [{ key: node.id, items }] });
    },
    [actions, removeNodes],
  );

  /** Removes wires. offerUndo is false when the wire is being moved rather than removed. */
  const onEdgesDelete = useCallback(
    (deleted: FlowEdge[], offerUndo = true) => {
      // One change per input port, so deleting several wires of a port keeps none of them.
      const byPort = new Map<string, { machine: string; node: string; port: string; before: Ref[]; refs: Ref[] }>();
      for (const { data } of deleted) {
        if (!data) continue;
        const key = `${nodeKey(data.machine, data.node)}:${data.port}`;
        const before = state.nodes[data.machine]?.[data.node]?.inputs[data.port] ?? [];
        const entry = byPort.get(key) ?? { machine: data.machine, node: data.node, port: data.port, before, refs: before };
        byPort.set(key, { ...entry, refs: entry.refs.filter((r) => !sameRef(r, data.ref)) });
      }
      const changes = [...byPort.values()];
      for (const { machine, node, port, refs } of changes) patch(machine, node, { inputs: { [port]: refs } });
      if (!offerUndo || changes.length === 0) return;
      setUndoable({
        message: deleted.length === 1 ? text.wireRemoved : text.wiresRemoved,
        run: async () => {
          // Put back the removed wires and keep any added since.
          for (const { machine, node, port, before } of changes) {
            const current = latest.current.nodes[machine]?.[node];
            const now = current?.inputs[port] ?? [];
            // A single input holds one wire: the removed one replaces whatever took its place.
            const def = inputPort(current && typesOf(latest.current, machine)[current.type], port);
            const many = def ? def.many === true : true;
            patch(machine, node, { inputs: { [port]: many ? [...now, ...before.filter((r) => !now.some((n) => sameRef(n, r)))] : before } });
          }
        },
      });
    },
    [state.nodes, patch],
  );

  /** Right-click on a wire: delete it, or say why a host wire stays. */
  const onEdgeContextMenu = useCallback(
    (event: ReactMouseEvent, edge: FlowEdge) => {
      event.preventDefault();
      const screen = { x: event.clientX, y: event.clientY };
      const target = nodes.find((n) => n.id === edge.target);
      if (edge.deletable !== false) {
        setMenu({ label: text.wireMenu, screen, groups: [{ key: edge.id, items: [{ key: "delete", label: text.deleteWire, run: () => { setMenu(null); onEdgesDelete([edge]); } }] }] });
        return;
      }
      const items: MenuItem[] = target && target.deletable !== false
        ? [{ key: "delete-node", label: text.deleteNode, run: () => { setMenu(null); removeNodes([target]); } }]
        : [];
      setMenu({ label: text.wireMenu, screen, groups: [{ key: edge.id, items }], note: text.hostWireStays, empty: text.hostWireStays });
    },
    [nodes, onEdgesDelete, removeNodes],
  );

  const find = useCallback((id: string | null) => nodes.find((n) => n.id === id), [nodes]);

  // A wire joins an output to an input of the same port type.
  const isValidConnection = useCallback(
    (connection: Connection | Edge) => {
      const source = find(connection.source);
      const target = find(connection.target);
      if (!source || !target || source.id === target.id || source.data.offline || target.data.offline) return false;
      const from = outputPort(source.data.type, connection.sourceHandle);
      const to = inputPort(target.data.type, connection.targetHandle);
      if (!from || !to || from.type !== to.type) return false;
      // A host wire from the node's own computer changes nothing; from another computer it moves the node.
      return to.type !== "host" || source.data.machine.id !== target.data.machine.id;
    },
    [find],
  );

  const onConnect = useCallback(
    (connection: Connection) => {
      const source = find(connection.source);
      const target = find(connection.target);
      const port = inputPort(target?.data.type, connection.targetHandle);
      if (!source || !target || !port || !connection.sourceHandle) return;
      const { node, machine } = target.data;
      if (port.type === "host") {
        // shortcut: saved secrets stay on their owner; a server-side move is needed to migrate them.
        if (node.secretSet?.length) { setError(text.moveSecrets); return; }
        const to = source.data.machine.id;
        // Create first: if that fails, nothing has been deleted.
        createNode(to, { type: node.type, title: node.title, position: node.position, fields: node.fields, inputs: { ...node.inputs, [port.name]: [hostRef(to)] } })
          .then(async (created) => {
            const changed: { machine: string; id: string; inputs: Record<string, Ref[]> }[] = [];
            let skipped = false;
            try {
              for (const [owner, owned] of Object.entries(state.nodes)) {
                for (const dependent of Object.values(owned)) {
                  const inputs: Record<string, Ref[]> = {};
                  for (const [name, refs] of Object.entries(dependent.inputs)) {
                    if (refs.some((r) => r.machine === machine.id && r.node === node.id)) {
                      inputs[name] = refs.map((r) => r.machine === machine.id && r.node === node.id ? { ...r, machine: to, node: created.id } : r);
                    }
                  }
                  if (Object.keys(inputs).length === 0) continue;
                  if (state.machines[owner]?.state !== "online") { skipped = true; continue; }
                  await patchNode(owner, dependent.id, { inputs });
                  changed.push({ machine: owner, id: dependent.id, inputs: Object.fromEntries(Object.keys(inputs).map((name) => [name, dependent.inputs[name]])) });
                }
              }
              await deleteNode(machine.id, node.id);
            } catch (reason) {
              // Keep the copy if rollback fails: some wires may still point at it.
              try {
                for (const previous of changed.reverse()) await patchNode(previous.machine, previous.id, { inputs: previous.inputs });
                await deleteNode(to, created.id);
              } catch { throw new ApiError(text.moveIncomplete); }
              throw reason;
            }
            if (skipped) setError(text.moveOffline);
          })
          .catch(fail);
        return;
      }
      const ref: Ref = { machine: source.data.machine.id, node: source.data.node.id, port: connection.sourceHandle };
      const existing = node.inputs[port.name] ?? [];
      if (existing.some((r) => sameRef(r, ref))) return;
      patch(machine.id, node.id, { inputs: { [port.name]: port.many ? [...existing, ref] : [ref] } });
    },
    [find, fail, patch, state],
  );

  /** Wire dropped on an input: offer the node types with a matching output, and wire the new node into it. */
  const addFromInput = useCallback(
    (to: Ref, screen: Position) => {
      const target = state.nodes[to.machine]?.[to.node];
      const port = inputPort(typesOf(state, to.machine)[target?.type ?? ""], to.port);
      if (!target || !port || port.type === "host") return;
      const flowPosition = screenToFlowPosition(screen);
      const items = Object.values(typesOf(state, to.machine))
        .filter((t) => t.name !== "computer" && t.outputs?.some((p) => p.type === port.type))
        .sort(byTitle)
        .map((t) => ({
          key: t.name,
          label: titleOf(t),
          // Placed left of the drop so the new node feeds the input from the usual side.
          run: () => createAt(to.machine, t, { x: flowPosition.x - 300, y: flowPosition.y }, undefined, (created) => {
            const out = t.outputs?.find((p) => p.type === port.type);
            if (!out) return;
            const ref: Ref = { machine: to.machine, node: created.id, port: out.name };
            const existing = state.nodes[to.machine]?.[to.node]?.inputs[to.port] ?? [];
            patch(to.machine, to.node, { inputs: { [to.port]: port.many ? [...existing, ref] : [ref] } });
          }),
        }));
      setMenu({ label: text.addNode, screen, groups: [{ key: to.machine, items }], empty: text.noCompatibleNodes });
    },
    [state, screenToFlowPosition, createAt, patch],
  );

  /** The wire a drop on a node's body makes: the first matching port, preferring one with no wire yet. */
  const bodyConnection = useCallback(
    (from: FlowNode, fromType: HandleType, fromPort: string, dropped: FlowNode): Connection | undefined => {
      if (dropped.id === from.id) return undefined;
      let connection: Connection | undefined;
      if (fromType === "source") {
        const type = outputPort(from.data.type, fromPort)?.type;
        const candidates = (dropped.data.type?.inputs ?? []).filter((p) => p.type === type);
        const port = candidates.find((p) => !dropped.data.node.inputs[p.name]?.length) ?? candidates[0];
        if (port) connection = { source: from.id, sourceHandle: fromPort, target: dropped.id, targetHandle: port.name };
      } else {
        const type = inputPort(from.data.type, fromPort)?.type;
        const port = dropped.data.type?.outputs?.find((p) => p.type === type);
        if (port) connection = { source: dropped.id, sourceHandle: port.name, target: from.id, targetHandle: fromPort };
      }
      // Never by accident: a host wire moves the node to another computer.
      if (!connection || inputPort(find(connection.target)?.data.type, connection.targetHandle)?.type === "host") return undefined;
      return isValidConnection(connection) ? connection : undefined;
    },
    [find, isValidConnection],
  );

  const onConnectEnd = useCallback(
    (event: MouseEvent | TouchEvent, connection: FinalConnectionState) => {
      const from = connection.fromNode as FlowNode | null;
      const handle = connection.fromHandle;
      if (connection.isValid || !from || !handle?.id || from.data.offline) return;
      const { screen, dropped, onPane } = dropPoint(event, find);
      if (dropped) {
        const wire = bodyConnection(from, handle.type, handle.id, dropped);
        if (wire) onConnect(wire);
        return;
      }
      if (!onPane) return;
      const ref = { machine: from.data.machine.id, node: from.data.node.id, port: handle.id };
      if (handle.type === "source") {
        if (outputPort(from.data.type, handle.id)) actions.addFromOutput(ref, screen);
      } else addFromInput(ref, screen);
    },
    [actions, addFromInput, bodyConnection, find, onConnect],
  );

  /** A wire end dragged to another port moves the wire there. */
  const onReconnect = useCallback(
    (old: FlowEdge, connection: Connection) => {
      if (!old.data || !connection.sourceHandle || !connection.targetHandle) return;
      if (connection.target !== old.target || connection.targetHandle !== old.targetHandle) {
        onEdgesDelete([old], false);
        onConnect(connection);
        return;
      }
      const source = find(connection.source);
      const target = find(connection.target);
      const port = inputPort(target?.data.type, connection.targetHandle);
      if (!source || !target || !port) return;
      const { machine, node } = old.data;
      const ref: Ref = { machine: source.data.machine.id, node: source.data.node.id, port: connection.sourceHandle };
      const kept = (state.nodes[machine]?.[node]?.inputs[port.name] ?? []).filter((r) => !sameRef(r, old.data!.ref) && !sameRef(r, ref));
      patch(machine, node, { inputs: { [port.name]: port.many ? [...kept, ref] : [ref] } });
    },
    [find, onConnect, onEdgesDelete, patch, state.nodes],
  );

  /** A wire end dropped on a node body joins it there; dropped anywhere else, the wire is removed. */
  const onReconnectEnd = useCallback(
    (event: MouseEvent | TouchEvent, edge: FlowEdge, fixedType: HandleType, connection: FinalConnectionState) => {
      if (connection.isValid || edge.deletable === false) return;
      const { dropped } = dropPoint(event, find);
      const fixed = find(fixedType === "source" ? edge.source : edge.target);
      const fixedPort = fixedType === "source" ? edge.sourceHandle : edge.targetHandle;
      const wire = dropped && fixed && fixedPort ? bodyConnection(fixed, fixedType, fixedPort, dropped) : undefined;
      if (wire) onReconnect(edge, wire);
      else onEdgesDelete([edge]);
    },
    [bodyConnection, find, onEdgesDelete, onReconnect],
  );

  return (
    <ActionsContext.Provider value={actions}>
      <PluginControls state={state} toolbar={<><NodeSwitcher state={state} /><LanguageSwitch />{viewer.loopback && <ConnectionSettings />}</>}>
      <ReactFlow
        nodes={nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        onNodesChange={onNodesChange}
        onEdgesChange={onEdgesChange}
        onNodeDragStop={onNodeDragStop}
        onNodesDelete={removeNodes}
        onPaneContextMenu={onPaneContextMenu}
        onNodeContextMenu={onNodeContextMenu}
        onEdgeContextMenu={onEdgeContextMenu}
        // Only a pan or zoom the user makes closes the menu; a programmatic move (the first fit-view) has no event.
        onMoveStart={(event) => { if (event) setMenu(null); }}
        onEdgesDelete={onEdgesDelete}
        onConnect={onConnect}
        onConnectEnd={onConnectEnd}
        onReconnect={onReconnect}
        onReconnectEnd={onReconnectEnd}
        reconnectRadius={16}
        isValidConnection={isValidConnection}
        onPaneClick={() => setMenu(null)}
        deleteKeyCode={["Delete", "Backspace"]}
        colorMode="system"
        minZoom={0.2}
        fitView
        fitViewOptions={{ maxZoom: 1, padding: 0.3 }}
      >
        <Background />
        <Controls showInteractive={false}>
          {nodes.length > 0 && <CanvasHelp onboarding={nodes.every((n) => n.data.node.type === "computer")} />}
        </Controls>
      </ReactFlow>

      <Brand state={state} />
      {nodes.length === 0 && <p className="empty">{text.connecting}</p>}
      {connected && <AddComputer state={state} />}
      {connected && state.tailnet?.available === false && <p className="bar" role="status" data-testid="tailnet-bar">{tailnetMessage(state.tailnet)}</p>}
      {!connected && (
        <p className="bar" role="status">
          {expired ? text.tokenExpired : text.reconnecting}
        </p>
      )}
      {undoable && (
        <p className="bar undo" role="status" data-testid="undo-bar">
          {undoable.message}
          <button type="button" onClick={undoDelete}>{text.undo}</button>
        </p>
      )}
      {error !== null && (
        <p className="bar error" role="alert" data-testid="error-bar">
          {error}
          <button type="button" onClick={() => setError(null)}>
            {text.dismiss}
          </button>
        </p>
      )}
      {menu && (
        <div
          ref={menuElement}
          className="menu"
          role="menu"
          tabIndex={-1}
          aria-label={menu.label}
          style={{ left: menu.screen.x, top: menu.screen.y }}
          onKeyDown={(e) => {
            // While an IME composes, Enter commits and Escape cancels the composition; neither is a menu command.
            if (e.nativeEvent.isComposing || e.keyCode === 229) return;
            if (e.key === "Escape") {
              if (menuDraft) {
                setMenuDraft("");
                setMenuQuery("");
                menuInput.current?.focus();
              } else setMenu(null);
              return;
            }
            const items = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>("button[role=menuitem]"));
            const inFilter = e.target === menuInput.current;
            if (inFilter && e.key === "Enter") {
              e.preventDefault();
              items[0]?.click();
              return;
            }
            const query = inFilter ? null : nextQuery(menuDraft, e);
            if (query !== null && menuInput.current) {
              // Typing on an item goes to the filter box, which keeps the focus for the rest of the word.
              e.preventDefault();
              setMenuDraft(query);
              setMenuQuery(query);
              menuInput.current.focus();
              return;
            }
            const moves = inFilter ? ["ArrowDown", "ArrowUp"] : ["ArrowDown", "ArrowUp", "Home", "End"];
            if (!moves.includes(e.key) || items.length === 0) return;
            e.preventDefault();
            const index = items.indexOf(document.activeElement as HTMLButtonElement);
            const down = e.key === "ArrowDown";
            const next = e.key === "Home" ? 0 : e.key === "End" ? items.length - 1 : index < 0 ? (down ? 0 : items.length - 1) : (index + (down ? 1 : -1) + items.length) % items.length;
            items[next].focus();
          }}
        >
          {menu.note && menu.groups.some((g) => g.items.length > 0) && <p className="menu-empty">{menu.note}</p>}
          {menu.groups.length === 0 || menu.groups.every((g) => g.items.length === 0) ? (
            <p className="menu-empty">{menu.empty}</p>
          ) : (
            // An editable box is the only place an IME composes, so it holds the focus from the start.
            <input
              ref={menuInput}
              className="menu-filter"
              type="text"
              autoFocus
              aria-label={text.menuFilter}
              placeholder={text.menuFilter}
              value={menuDraft}
              onChange={(e) => {
                setMenuDraft(e.target.value);
                if (!(e.nativeEvent as InputEvent).isComposing) setMenuQuery(e.target.value);
              }}
              onCompositionEnd={(e) => setMenuQuery(e.currentTarget.value)}
            />
          )}
          {menu.groups.some((g) => g.items.length > 0) && (filterGroups(menu.groups, menuQuery).length === 0 ? (
            <p className="menu-empty">{text.menuNoMatch}</p>
          ) : (
            filterGroups(menu.groups, menuQuery).map((group) => (
              <div role="group" key={group.key} aria-label={group.label}>
                {group.label && <p className="menu-heading">{group.label}</p>}
                {group.items.map((item) => (
                  <button type="button" role="menuitem" key={item.key} onClick={item.run}>
                    {item.label}
                  </button>
                ))}
              </div>
            ))
          ))}
        </div>
      )}
      </PluginControls>
    </ActionsContext.Provider>
  );
}

/** Built-in types are named in the reader's language; plugin types name themselves. */
function titleOf(type: NodeType): string {
  return type.name === "load" ? text.load : type.name === "screen-view" ? text.screenView : type.name === "terminal" ? text.terminal : type.name === "workspace" ? text.workspace : type.title;
}

export function Canvas() {
  return (
    <ReactFlowProvider>
      <Graph />
    </ReactFlowProvider>
  );
}
