import { useReactFlow } from "@xyflow/react";
import { useEffect, useRef, useState } from "react";
import { DialogHeader } from "./DialogHeader";
import { flowId, formatBytes, type State } from "./graph";
import { text } from "./i18n";

const FOCUS_MS = 250;

/** One line of live load for a computer, or "" while none has arrived. */
export function loadSummary(metrics: State["metrics"][string] | undefined): string {
  if (!metrics) return "";
  const parts: string[] = [];
  if (metrics.cpuPercent != null) parts.push(`${text.cpu} ${Math.round(metrics.cpuPercent)}%`);
  if (metrics.memoryUsedBytes != null && metrics.memoryTotalBytes) parts.push(`${text.memory} ${formatBytes(metrics.memoryUsedBytes)} / ${formatBytes(metrics.memoryTotalBytes)}`);
  if (metrics.gpu?.usagePercent != null) parts.push(`GPU ${Math.round(metrics.gpu.usagePercent)}%`);
  return parts.join(" · ");
}

/** A list of every computer and node, for a small screen where the canvas shows only a few at a time. */
export function NodeSwitcher({ state }: { state: State }) {
  const [open, setOpen] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const { fitView } = useReactFlow();
  useEffect(() => {
    if (open) dialog.current?.showModal();
    else dialog.current?.close();
  }, [open]);
  const machines = Object.values(state.machines).sort((a, b) => Number(b.self) - Number(a.self) || a.name.localeCompare(b.name));
  const focus = (machine: string, node: string) => {
    setOpen(false);
    void fitView({ nodes: [{ id: flowId(machine, node) }], duration: FOCUS_MS, maxZoom: 1, padding: 0.05 });
  };
  return (
    <>
      <button type="button" className="node-switcher-button" onClick={() => setOpen(true)}>{text.nodeList}</button>
      <dialog ref={dialog} className="sheet node-switcher" aria-labelledby="node-switcher-title" onClose={() => setOpen(false)}>
        <DialogHeader id="node-switcher-title" title={text.nodeList} description={text.nodeListHelp} onClose={() => setOpen(false)} />
        <div className="sheet-body">
          {machines.map((m) => {
            const nodes = Object.values(state.nodes[m.id] ?? {}).sort((a, b) => Number(b.id === "computer") - Number(a.id === "computer") || a.title.localeCompare(b.title));
            const load = m.state === "online" ? loadSummary(state.metrics[m.id]) : "";
            return (
              <section className="sheet-section" key={m.id} aria-label={m.name}>
                <h3>{m.name}</h3>
                <p className="field-note">{[m.self ? text.thisComputer : null, m.state === "online" ? text.online : text.offline, load].filter(Boolean).join(" · ")}</p>
                <ul className="node-switcher-list">
                  {nodes.map((n) => (
                    <li key={n.id}>
                      <button type="button" onClick={() => focus(m.id, n.id)}>{n.title}</button>
                    </li>
                  ))}
                </ul>
              </section>
            );
          })}
        </div>
      </dialog>
    </>
  );
}
