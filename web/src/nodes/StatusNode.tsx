import type { NodeData } from "../graph";
import { text } from "../i18n";
import { Rows } from "./Fields";

export function StatusFace({ data }: { data: NodeData }) {
  return data.node.inputs.status?.length
    ? <Rows value={data.statusInput} />
    : <p className="notice">{text.wireStatus}</p>;
}
