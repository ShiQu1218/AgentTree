import type { NodeData } from "../graph";
import { text } from "../i18n";

const stateText = { online: text.online, offline: text.offline, incompatible: text.incompatible };

/** The body of a Computer node. */
export function ComputerFace({ data }: { data: NodeData }) {
  const { machine, showDns, update } = data;
  return (
    <>
      <p className="sub">
        {[machine.self ? text.thisComputer : null, machine.os, stateText[machine.state]].filter(Boolean).join(" · ")}
      </p>
      {showDns && <p className="sub mono">{machine.dnsName}</p>}
      {update && <p className="notice">{update === "this" ? text.updateThis : text.updateThat}</p>}
    </>
  );
}
