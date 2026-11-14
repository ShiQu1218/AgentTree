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
  type NodeChange,
} from "@xyflow/react";
import { useCallback, useEffect, useMemo, useReducer, useState } from "react";
import { ApiError, callNode, connect, createNode, deleteNode, localInfo, patchNode, type NodeType, type Position, type Ref } from "./api";
import { ConnectionSettings } from "./ConnectionSettings";
import { BUILTIN_TYPES, empty, inputPort, modelUseCount, outputPort, reduce, toFlow, typesOf, type FlowEdge, type FlowNode, type State } from "./graph";
import { text } from "./i18n";
import { PluginControls } from "./Plugins";
import { NodeView } from "./nodes/NodeView";
import { ActionsContext, type Actions } from "./nodes/Title";

const nodeTypes = { node: NodeView };

/** The menu shown after a wire is dropped on empty canvas: which nodes can take that wire. */
interface AddMenu {
  /** The output the wire was dragged from. The new node is created on its machine. */
  from: Ref;
  portType: string;
  choices: NodeType[];
  screen: Position;
  flow: Position;
}

function hostRef(machine: string): Ref {
  return { machine, node: "computer", port: "host" };
}

function pickAgentType(types: Record<string, NodeType>): NodeType | undefined {
  const candidates = Object.values(types).filter((t) => t.face === "agent").sort((a, b) => a.title.localeCompare(b.title));
  return candidates.find((t) => t.name === "claude-code.agent") ?? candidates[0];
}

function collectLLMRefs(state: State, preferredMachine: string): Ref[] {
  const order = [preferredMachine, ...Object.keys(state.machines).filter((id) => id !== preferredMachine)];
  const refs: Ref[] = [];
  for (const owner of order) {
    if (state.machines[owner]?.state !== "online") continue;
    const ownerTypes = typesOf(state, owner);
    for (const node of Object.values(state.nodes[owner] ?? {})) {
      const llmOut = ownerTypes[node.type]?.outputs?.find((p) => p.type === "llm");
      if (llmOut) refs.push({ machine: owner, node: node.id, port: llmOut.name });
    }
  }
  return refs;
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
  const [menu, setMenu] = useState<AddMenu | null>(null);
  // Bumped after a failed request so the canvas returns to what the server last reported.
  const [resync, bumpResync] = useReducer((n: number) => n + 1, 0);
  const { screenToFlowPosition } = useReactFlow();

  useEffect(() => connect(dispatch, setConnected, setExpired), []);

  useEffect(() => {
    let active = true;
    void localInfo().then((info) => {
      if (active && info.warnings?.length) setError(info.warnings.join("\n"));
    }).catch(() => undefined);
    return () => { active = false; };
  }, []);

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
        .then((updated) => dispatch({ type: "node", machine, data: { node: updated } }))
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
        const choices = Object.values(typesOf(state, from.machine)).filter((t) => t.name !== "computer" && t.inputs?.some((p) => p.type === port.type));
        if (choices.length) setMenu({ from, portType: port.type, choices: choices.sort((a, b) => a.title.localeCompare(b.title)), screen, flow: screenToFlowPosition(screen) });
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
        if (!existingTerminal) {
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
        const notRunning = !sessionValue || agentState?.status.message === "Not started" || agentState?.status.state === "error";
        if (notRunning && agentState?.status.state !== "starting") {
          await callNode(machine, agentId, "start");
        }
      },
    }),
    [patch, nodes, state, screenToFlowPosition, fail],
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

  const onNodesDelete = useCallback(
    (deleted: FlowNode[]) => {
      for (const { data } of deleted) {
        deleteNode(data.machine.id, data.node.id).catch(fail);
      }
    },
    [fail],
  );

  const onEdgesDelete = useCallback(
    (deleted: FlowEdge[]) => {
      for (const { data } of deleted) {
        if (!data) continue;
        const refs = state.nodes[data.machine]?.[data.node]?.inputs[data.port] ?? [];
        patch(data.machine, data.node, { inputs: { [data.port]: refs.filter((r) => !sameRef(r, data.ref)) } });
      }
    },
    [state.nodes, patch],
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

  const onConnectEnd = useCallback(
    (event: MouseEvent | TouchEvent, connection: FinalConnectionState) => {
      const from = connection.fromNode as FlowNode | null;
      const droppedOnCanvas = event.target instanceof Element && event.target.classList.contains("react-flow__pane");
      const port = outputPort(from?.data.type, connection.fromHandle?.id);
      if (connection.isValid || !droppedOnCanvas || !from || !port || from.data.offline || connection.fromHandle?.type !== "source") return;
      const point = "changedTouches" in event ? event.changedTouches[0] : event;
      actions.addFromOutput({ machine: from.data.machine.id, node: from.data.node.id, port: port.name }, { x: point.clientX, y: point.clientY });
    },
    [actions],
  );

  const add = (target: AddMenu, type: NodeType) => {
    setMenu(null);
    const machine = target.from.machine;
    const inputs: Record<string, Ref[]> = {};
    if (inputPort(type, "host")) inputs.host = [hostRef(machine)];
    const wired = type.inputs?.find((p) => p.type === target.portType);
    if (wired && target.portType !== "host") inputs[wired.name] = [target.from];
    const position = { x: Math.round(target.flow.x), y: Math.round(target.flow.y) };
    createNode(machine, { type: type.name, title: titleOf(type), position, inputs })
      .then((created) => dispatch({ type: "node", machine, data: { node: created } }))
      .catch(fail);
  };

  return (
    <ActionsContext.Provider value={actions}>
      <PluginControls state={state} toolbar={<ConnectionSettings />}>
      <ReactFlow
        nodes={nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        onNodesChange={onNodesChange}
        onEdgesChange={onEdgesChange}
        onNodeDragStop={onNodeDragStop}
        onNodesDelete={onNodesDelete}
        onEdgesDelete={onEdgesDelete}
        onConnect={onConnect}
        onConnectEnd={onConnectEnd}
        isValidConnection={isValidConnection}
        onPaneClick={() => setMenu(null)}
        deleteKeyCode={["Delete", "Backspace"]}
        colorMode="system"
        minZoom={0.2}
        fitView
        fitViewOptions={{ maxZoom: 1, padding: 0.3 }}
      >
        <Background />
        <Controls showInteractive={false} />
      </ReactFlow>

      {nodes.length === 0 && <p className="empty">{text.connecting}</p>}
      {connected && state.tailnet?.available === false && <p className="bar" role="status" data-testid="tailnet-bar">{text.tailnetDown} {state.tailnet.reason}</p>}
      {!connected && (
        <p className="bar" role="status">
          {expired ? text.tokenExpired : text.reconnecting}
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
          className="menu"
          role="menu"
          aria-label={menu.portType === "host" ? text.addMenu : text.addNode}
          style={{ left: menu.screen.x, top: menu.screen.y }}
          onKeyDown={(e) => {
            if (e.key === "Escape") setMenu(null);
            if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
            e.preventDefault();
            const items = Array.from(e.currentTarget.querySelectorAll("button"));
            const index = items.indexOf(document.activeElement as HTMLButtonElement);
            const next = e.key === "Home" ? 0 : e.key === "End" ? items.length - 1 : (index + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
            items[next]?.focus();
          }}
        >
          {menu.choices.map((type, index) => (
            <button type="button" role="menuitem" key={type.name} autoFocus={index === 0} onClick={() => add(menu, type)}>
              {titleOf(type)}
            </button>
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
