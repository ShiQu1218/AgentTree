import { useEffect, useState } from "react";
import { nodeLog } from "../api";
import type { NodeData } from "../graph";
import { text } from "../i18n";

export function NodeLog({ data }: { data: NodeData }) {
  const [open, setOpen] = useState(false);
  const [lines, setLines] = useState<string[] | null>(null);
  const [error, setError] = useState(false);
  useEffect(() => {
    if (!open) return;
    let active = true;
    setLines(null);
    setError(false);
    nodeLog(data.machine.id, data.node.id).then((result) => {
      if (!result || !Array.isArray(result.lines) || result.lines.some((line) => typeof line !== "string")) throw new Error();
      if (active) setLines(result.lines);
    }).catch(() => { if (active) setError(true); });
    return () => { active = false; };
  }, [open, data.machine.id, data.node.id]);
  return <div className="node-log nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? text.hideLog : text.showLog}</button>
    {open && (error ? <p role="alert">{text.logFailed}</p> : lines === null ? <p role="status">{text.loading}</p> : <pre className="nowheel" tabIndex={0}>{lines.join("\n") || text.emptyLog}</pre>)}
  </div>;
}
