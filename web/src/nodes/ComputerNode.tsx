import { Handle, Position, type NodeProps } from "@xyflow/react";
import type { FlowNode } from "../graph";
import { text } from "../i18n";
import { Title } from "./Title";

const stateText = { online: text.online, offline: text.offline, incompatible: text.incompatible };

export function ComputerNode({ data }: NodeProps<FlowNode>) {
  const { machine, node, offline, showDns, update } = data;
  return (
    <div className="node computer" data-testid="node-computer">
      <header>
        <span className={`dot ${machine.state}`} aria-hidden="true" />
        <Title machine={machine.id} node={node.id} title={node.title} locked={offline} />
      </header>
      <p className="sub">
        {[machine.self ? text.thisComputer : null, machine.os, stateText[machine.state]].filter(Boolean).join(" · ")}
      </p>
      {showDns && <p className="sub mono">{machine.dnsName}</p>}
      {update && <p className="notice">{update === "this" ? text.updateThis : text.updateThat}</p>}
      <Handle type="source" position={Position.Right} id="host" title={text.addMenu} />
    </div>
  );
}
