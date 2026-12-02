import { useContext, useState } from "react";
import { callNode } from "../api";
import type { NodeData } from "../graph";
import { text } from "../i18n";
import { Fields } from "./Fields";
import { ActionsContext } from "./Title";

export function AgentFace({ data }: { data: NodeData }) {
  const { openAgentTerminal } = useContext(ActionsContext);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function act(action: string) {
    setBusy(true);
    setError("");
    try { await callNode(data.machine.id, data.node.id, action); }
    catch (error) { setError(error instanceof Error && error.message ? error.message : text.requestFailed); }
    finally { setBusy(false); }
  }
  async function openTerminal() {
    if (!openAgentTerminal) return;
    setBusy(true);
    setError("");
    try { await openAgentTerminal(data.machine.id, data.node.id); }
    catch (err) { setError(err instanceof Error && err.message ? err.message : text.requestFailed); }
    finally { setBusy(false); }
  }
  return <>
    <Fields data={data} />
    <div className="node-actions agent-actions nodrag" onKeyDown={(e) => e.stopPropagation()}>
      <div className="segmented" role="group" aria-label={text.agentControls}>
        {(["start", "stop", "restart"] as const).map((action) => <button type="button" key={action} disabled={data.offline || busy || data.state?.status.state === "starting"} onClick={() => void act(action)}>{text[action]}</button>)}
      </div>
      {openAgentTerminal && <button type="button" className="quick-action" disabled={data.offline || busy} onClick={() => void openTerminal()}>{text.openTerminal}</button>}
    </div>
    {error && <p role="alert">{error}</p>}
  </>;
}
