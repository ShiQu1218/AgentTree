import {
  applyNodeChanges,
  Background,
  Controls,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  type Connection,
  type Edge,
  type FinalConnectionState,
  type NodeChange,
} from "@xyflow/react";
import { useCallback, useEffect, useMemo, useReducer, useState } from "react";
import { ApiError, connect, createNode, deleteNode, patchNode, type Position, type Ref } from "./api";
import { empty, reduce, toFlow, type FlowNode } from "./graph";
import { text } from "./i18n";
import { ComputerNode } from "./nodes/ComputerNode";
import { LoadNode } from "./nodes/LoadNode";
import { ActionsContext, type Actions } from "./nodes/Title";

const nodeTypes = { computer: ComputerNode, load: LoadNode };

interface AddMenu {
  machine: string;
  screen: Position;
  flow: Position;
}

function hostRef(machine: string): Ref {
  return { machine, node: "computer", port: "host" };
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
  const [error, setError] = useState<string | null>(null);
  const [nodes, setNodes] = useState<FlowNode[]>([]);
  const [menu, setMenu] = useState<AddMenu | null>(null);
  // Bumped after a failed request so the canvas returns to what the server last reported.
  const [resync, bumpResync] = useReducer((n: number) => n + 1, 0);
  const { screenToFlowPosition } = useReactFlow();

  useEffect(() => connect(dispatch, setConnected), []);

  const flow = useMemo(() => toFlow(state), [state]);
  useEffect(() => setNodes((previous) => merge(previous, flow.nodes)), [flow, resync]);

  const fail = useCallback((reason: unknown) => {
    setError(reason instanceof ApiError && reason.message ? reason.message : text.requestFailed);
    bumpResync();
  }, []);

  const actions = useMemo<Actions>(
    () => ({
      rename: (machine, node, title) => {
        patchNode(machine, node, { title })
          .then((updated) => dispatch({ type: "node", machine, data: { node: updated } }))
          .catch(fail);
      },
    }),
    [fail],
  );

  const onNodesChange = useCallback((changes: NodeChange<FlowNode>[]) => setNodes((current) => applyNodeChanges(changes, current)), []);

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

  const find = useCallback((id: string | null) => nodes.find((n) => n.id === id), [nodes]);

  // A wire from a different computer onto a load node moves that node there.
  const isValidConnection = useCallback(
    (connection: Connection | Edge) => {
      const source = find(connection.source);
      const target = find(connection.target);
      return (
        source?.type === "computer" &&
        target?.type === "load" &&
        !source.data.offline &&
        !target.data.offline &&
        source.data.machine.id !== target.data.machine.id
      );
    },
    [find],
  );

  const onConnect = useCallback(
    (connection: Connection) => {
      const source = find(connection.source);
      const target = find(connection.target);
      if (!source || !target) return;
      const to = source.data.machine.id;
      const { node, machine } = target.data;
      // Create first: if that fails, nothing has been deleted.
      createNode(to, { type: node.type, title: node.title, position: node.position, inputs: { host: [hostRef(to)] } })
        .then((created) =>
          deleteNode(machine.id, node.id).catch((reason: unknown) => {
            // The original could not be removed, so take the copy back rather than leave two.
            void deleteNode(to, created.id).catch(() => undefined);
            throw reason;
          }),
        )
        .catch(fail);
    },
    [find, fail],
  );

  const onConnectEnd = useCallback(
    (event: MouseEvent | TouchEvent, connection: FinalConnectionState) => {
      const from = connection.fromNode as FlowNode | null;
      const droppedOnCanvas = event.target instanceof Element && event.target.classList.contains("react-flow__pane");
      if (connection.isValid || !droppedOnCanvas || from?.type !== "computer" || from.data.offline) return;
      const point = "changedTouches" in event ? event.changedTouches[0] : event;
      const screen = { x: point.clientX, y: point.clientY };
      setMenu({ machine: from.data.machine.id, screen, flow: screenToFlowPosition(screen) });
    },
    [screenToFlowPosition],
  );

  const addLoad = (target: AddMenu) => {
    setMenu(null);
    const position = { x: Math.round(target.flow.x), y: Math.round(target.flow.y) };
    createNode(target.machine, { type: "load", title: text.load, position, inputs: { host: [hostRef(target.machine)] } })
      .then((created) => dispatch({ type: "node", machine: target.machine, data: { node: created } }))
      .catch(fail);
  };

  return (
    <ActionsContext.Provider value={actions}>
      <ReactFlow
        nodes={nodes}
        edges={flow.edges}
        nodeTypes={nodeTypes}
        onNodesChange={onNodesChange}
        onNodeDragStop={onNodeDragStop}
        onNodesDelete={onNodesDelete}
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
      {!connected && (
        <p className="bar" role="status">
          {text.reconnecting}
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
          aria-label={text.addMenu}
          style={{ left: menu.screen.x, top: menu.screen.y }}
          onKeyDown={(e) => e.key === "Escape" && setMenu(null)}
        >
          <button type="button" role="menuitem" autoFocus onClick={() => addLoad(menu)}>
            {text.load}
          </button>
        </div>
      )}
    </ActionsContext.Provider>
  );
}

export function Canvas() {
  return (
    <ReactFlowProvider>
      <Graph />
    </ReactFlowProvider>
  );
}
