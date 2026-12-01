import { useEffect, useState } from "react";
import { nodeLog } from "../api";
import type { NodeData } from "../graph";
import { text } from "../i18n";

/** How often an open log is read again, so a starting node's progress shows. */
const REFRESH_MS = 2000;

export function NodeLog({ data }: { data: NodeData }) {
  const [open, setOpen] = useState(false);
  const [lines, setLines] = useState<string[] | null>(null);
  const [error, setError] = useState(false);
  useEffect(() => {
    if (!open) return;
    let active = true;
    let inFlight = false;
    setLines(null);
    setError(false);
    const load = () => {
      if (inFlight) return;
      inFlight = true;
      nodeLog(data.machine.id, data.node.id).then((result) => {
        if (!result || !Array.isArray(result.lines) || result.lines.some((line) => typeof line !== "string")) throw new Error();
        if (active) { setLines(result.lines); setError(false); }
      }).catch(() => { if (active) setError(true); }).finally(() => { inFlight = false; });
    };
    load();
    const timer = setInterval(load, REFRESH_MS);
    return () => { active = false; clearInterval(timer); };
  }, [open, data.machine.id, data.node.id]);
  return <div className="node-log nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? text.hideLog : text.showLog}</button>
    {open && <>
      {/* A failed refresh keeps the lines already shown. */}
      {lines !== null && <pre className="nowheel" tabIndex={0}>{lines.join("\n") || text.emptyLog}</pre>}
      {error ? <p role="alert">{text.logFailed}</p> : lines === null && <p role="status">{text.loading}</p>}
    </>}
  </div>;
}
