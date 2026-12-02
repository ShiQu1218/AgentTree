import { Handle, NodeResizer, Position, type NodeProps } from "@xyflow/react";
import { useContext, useRef, type ComponentType, type KeyboardEvent, type MouseEvent as ReactMouseEvent, type PointerEvent } from "react";
import type { FlowNode, NodeData } from "../graph";
import { text } from "../i18n";
import { ComputerFace, ComputerMeta } from "./ComputerNode";
import { AgentFace } from "./AgentNode";
import { Fields } from "./Fields";
import { LlmApiFace } from "./LlmApiNode";
import { LoadFace } from "./LoadNode";
import { ActionsContext, Title } from "./Title";
import { NodeLog } from "./NodeLog";
import { ScreenFace } from "./ScreenNode";
import { TerminalFace } from "./TerminalNode";
import { StatusFace } from "./StatusNode";
import { PluginFrame } from "./PluginFrame";
import { PluginsContext } from "../Plugins";

/**
 * Bodies for node types that are not a plain form. A type picks one with its
 * `face`. To add one: write the component, then list it here.
 */
const faces: Record<string, ComponentType<{ data: NodeData }>> = {
  agent: AgentFace,
  computer: ComputerFace,
  "llm-api": LlmApiFace,
  load: LoadFace,
  screen: ScreenFace,
  terminal: TerminalFace,
  status: StatusFace,
  "plugin-ui": PluginFrame,
};

const statusText: Record<string, string> = {
  starting: text.statusStarting,
  error: text.statusError,
  "offline-input": text.statusOfflineInput,
  "plugin-missing": text.pluginMissing,
};

function Status({ data }: { data: NodeData }) {
  if (!data.type) return <p className="notice">{text.pluginMissing}</p>;
  const status = data.state?.status;
  if (!status || (status.state === "ok" && !status.message)) return null;
  const label = statusText[status.state];
  return (
    <p className={`status ${status.state}`} data-testid="node-status">
      {[label, status.message].filter(Boolean).join(" ")}
    </p>
  );
}

/** Every node on the canvas: ports from its type, then its face or its field form. */
export function NodeView({ data, selected }: NodeProps<FlowNode>) {
  const plugins = useContext(PluginsContext);
  const { machine, node, offline, type } = data;
  const { addFromOutput } = useContext(ActionsContext);
  const pointerDown = useRef<{ x: number; y: number } | null>(null);
  const openAdd = (target: Element, port: string) => {
    const rect = target.closest(".node")!.getBoundingClientRect();
    addFromOutput({ machine: machine.id, node: node.id, port }, { x: rect.right + 12, y: rect.top });
  };
  const addKey = (event: KeyboardEvent, port: string) => {
    if (event.key !== "Enter" || offline) return;
    event.preventDefault();
    event.stopPropagation();
    openAdd(event.currentTarget, port);
  };
  const startHandlePress = (event: PointerEvent) => {
    pointerDown.current = event.button === 0 && !offline ? { x: event.clientX, y: event.clientY } : null;
  };
  const clickHandle = (event: ReactMouseEvent, port: string) => {
    const down = pointerDown.current;
    pointerDown.current = null;
    if (!down || offline || Math.hypot(event.clientX - down.x, event.clientY - down.y) > 5) return;
    event.stopPropagation();
    openAdd(event.currentTarget, port);
  };
  // Without its type, a node still shows the wires it has, so they do not vanish from the canvas.
  const inputs = type?.inputs ?? Object.keys(node.inputs).map((name) => ({ name, type: name === "host" ? "host" : "unknown" }));
  const outputs = type?.outputs ?? [];
  // The host wire says where a node lives; it sits on the node's edge without a label.
  const hostIn = inputs.find((p) => p.type === "host");
  const hostOut = outputs.find((p) => p.type === "host");
  const portsIn = inputs.filter((p) => p !== hostIn);
  const portsOut = outputs.filter((p) => p !== hostOut);
  const Face = type?.face ? faces[type.face] : undefined;
  return (
    <div className={`node ${type?.face ?? "plugin"}`} data-testid={`node-${type?.face ?? "plugin"}`} data-type={node.type}>
      {type?.face === "terminal" && <NodeResizer minWidth={360} minHeight={240} isVisible={selected && !offline} />}
      {hostIn && <Handle type="target" position={Position.Left} id={hostIn.name} className="port-host" />}
      <header>
        {type?.face === "computer" && <span className={`dot ${machine.state}`} aria-hidden="true" />}
        <Title machine={machine.id} node={node.id} title={node.title} locked={offline} selected={selected} />
      </header>
      {type?.face === "computer" ? <ComputerMeta data={data} /> : data.showDns && <p className="sub mono">{machine.dnsName}</p>}
      {(portsIn.length > 0 || portsOut.length > 0) && (
        <div className="ports">
          <div className="ports-in">
            {portsIn.map((p) => (
              <div className="port-row in" key={p.name}>
                <Handle type="target" position={Position.Left} id={p.name} className={`port-${p.type}`} title={p.type} />
                {p.name}
              </div>
            ))}
          </div>
          <div className="ports-out">
            {portsOut.map((p) => (
              <div className="port-row out" key={p.name}>
                {p.name}
                <Handle type="source" position={Position.Right} id={p.name} className={`port-${p.type}`} title={p.type} tabIndex={offline ? -1 : 0} role="button" aria-label={`${text.addNode}: ${p.name}`} onKeyDown={(e) => addKey(e, p.name)} onPointerDown={startHandlePress} onClick={(e) => clickHandle(e, p.name)} />
              </div>
            ))}
          </div>
        </div>
      )}
      {Face ? <Face key={`${machine.id}/${node.id}/${type?.plugin ?? ""}`} data={data} /> : type && <Fields data={data} />}
      <Status data={data} />
      {(data.state?.status.state === "error" || data.state?.status.state === "starting") && <NodeLog data={data} />}
      {!offline && (!type || data.state?.status.state === "plugin-missing") && plugins.canInstall(node.type) && (
        <button type="button" className="nodrag" onKeyDown={(e) => e.stopPropagation()} onClick={() => plugins.installMissing(machine.id, node.type)}>{text.installPlugin}</button>
      )}
      {hostOut && <Handle type="source" position={Position.Right} id={hostOut.name} className="port-host" title={text.addMenu} tabIndex={offline ? -1 : 0} role="button" aria-label={text.addMenu} onKeyDown={(e) => addKey(e, hostOut.name)} onPointerDown={startHandlePress} onClick={(e) => clickHandle(e, hostOut.name)} />}
    </div>
  );
}
