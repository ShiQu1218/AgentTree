import { useState } from "react";
import { callNode } from "../api";
import type { NodeData } from "../graph";
import { text } from "../i18n";
import { Fields } from "./Fields";

export function AgentFace({ data }: { data: NodeData }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function act(action: string) {
    setBusy(true);
    setError("");
    try { await callNode(data.machine.id, data.node.id, action); }
    catch (error) { setError(error instanceof Error ? error.message : text.requestFailed); }
    finally { setBusy(false); }
  }
  return <>
    <Fields data={data} />
    <div className="agent-actions nodrag" onKeyDown={(e) => e.stopPropagation()}>
      {(["start", "stop", "restart"] as const).map((action) => <button type="button" key={action} disabled={data.offline || busy || data.state?.status.state === "starting"} onClick={() => void act(action)}>{text[action]}</button>)}
    </div>
    {error && <p role="alert">{error}</p>}
  </>;
}
