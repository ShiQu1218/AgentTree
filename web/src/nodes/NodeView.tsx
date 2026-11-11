import { Handle, Position, type NodeProps } from "@xyflow/react";
import { useContext, type ComponentType } from "react";
import type { FlowNode, NodeData } from "../graph";
import { text } from "../i18n";
import { ComputerFace } from "./ComputerNode";
import { Fields } from "./Fields";
import { LoadFace } from "./LoadNode";
import { Title } from "./Title";
import { PluginsContext } from "../Plugins";

/**
 * Bodies for node types that are not a plain form. A type picks one with its
 * `face`. To add one: write the component, then list it here.
 */
const faces: Record<string, ComponentType<{ data: NodeData }>> = {
  computer: ComputerFace,
  load: LoadFace,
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
export function NodeView({ data }: NodeProps<FlowNode>) {
  const plugins = useContext(PluginsContext);
  const { machine, node, offline, type } = data;
  // Without its type, a node still shows the wires it has, so they do not vanish from the canvas.
  const inputs = type?.inputs ?? Object.keys(node.inputs).map((name) => ({ name, type: name === "host" ? "host" : "unknown" }));
  const outputs = type?.outputs ?? [];
  // The host wire says where a node lives; it sits on the node's edge without a label.
  const hostIn = inputs.find((p) => p.type === "host");
  const hostOut = outputs.find((p) => p.type === "host");
  const Face = type?.face ? faces[type.face] : undefined;
  return (
    <div className={`node ${type?.face ?? "plugin"}`} data-testid={`node-${type?.face ?? "plugin"}`} data-type={node.type}>
      {hostIn && <Handle type="target" position={Position.Left} id={hostIn.name} className="port-host" />}
      <header>
        {type?.face === "computer" && <span className={`dot ${machine.state}`} aria-hidden="true" />}
        <Title machine={machine.id} node={node.id} title={node.title} locked={offline} />
      </header>
      {inputs
        .filter((p) => p !== hostIn)
        .map((p) => (
          <div className="port-row in" key={p.name}>
            <Handle type="target" position={Position.Left} id={p.name} className={`port-${p.type}`} title={p.type} />
            {p.name}
          </div>
        ))}
      {outputs
        .filter((p) => p !== hostOut)
        .map((p) => (
          <div className="port-row out" key={p.name}>
            {p.name}
            <Handle type="source" position={Position.Right} id={p.name} className={`port-${p.type}`} title={p.type} />
          </div>
        ))}
      {Face ? <Face data={data} /> : type && <Fields data={data} />}
      <Status data={data} />
      {!offline && (!type || data.state?.status.state === "plugin-missing") && plugins.canInstall(node.type) && (
        <button type="button" className="nodrag" onKeyDown={(e) => e.stopPropagation()} onClick={() => plugins.installMissing(machine.id, node.type)}>{text.installPlugin}</button>
      )}
      {hostOut && <Handle type="source" position={Position.Right} id={hostOut.name} className="port-host" title={text.addMenu} />}
    </div>
  );
}
