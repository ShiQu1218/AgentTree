import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { callNode } from "../api";
import { text } from "../i18n";
import type { WidgetProps } from "./Fields";
import { Box } from "./Box";

interface Folder {
  path: string;
  parent: string | null;
  entries: { name: string; dir: boolean }[];
}

function Browser({ data, value, commit, close }: WidgetProps & { close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [path, setPath] = useState(typeof value === "string" ? value : "");
  const [folder, setFolder] = useState<Folder | null>(null);
  const [error, setError] = useState(false);
  const [loading, setLoading] = useState(true);
  const dismiss = () => {
    dialog.current?.close();
    close();
  };
  useEffect(() => {
    const element = dialog.current!;
    element.showModal();
    return () => element.close();
  }, []);
  useEffect(() => {
    let active = true;
    setLoading(true);
    setError(false);
    callNode<Folder>(data.machine.id, data.node.id, "browse", { path }).then((result) => {
      if (!result || typeof result.path !== "string" || !(result.parent === null || typeof result.parent === "string") || !Array.isArray(result.entries) || result.entries.some((entry) => !entry || typeof entry.name !== "string" || typeof entry.dir !== "boolean")) throw new Error();
      if (active) setFolder(result);
    }).catch(() => { if (active) setError(true); }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [path, data.machine.id, data.node.id]);
  return createPortal(
    <dialog ref={dialog} className="folder-dialog nodrag nowheel" aria-label={text.browse} onCancel={(e) => { e.preventDefault(); dismiss(); }} onKeyDown={(e) => {
      e.stopPropagation();
      if (e.key !== "Tab") return;
      const buttons = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>("button:not(:disabled)"));
      const first = buttons[0];
      const last = buttons[buttons.length - 1];
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last?.focus(); }
      if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first?.focus(); }
    }}>
      <p className="mono">{folder?.path ?? path}</p>
      {loading ? <p role="status">{text.loading}</p> : error ? <p role="alert">{text.browseFailed}</p> : folder && <>
        <button type="button" disabled={!folder.parent || folder.parent === folder.path} onClick={() => setPath(folder.parent!)}>{text.parentFolder}</button>
        <div className="folder-list nowheel">{folder.entries.filter((entry) => entry.dir).map((entry) => <button type="button" key={entry.name} onClick={() => setPath(folder.path === "/" && /^[a-z]:$/i.test(entry.name) ? `${entry.name}\\` : `${folder.path.replace(/[\\/]$/, "")}${/^(?:[a-z]:\\|\\\\)/i.test(folder.path) ? "\\" : "/"}${entry.name}`)}>{entry.name}</button>)}</div>
      </>}
      <footer>
        <button type="button" disabled={loading || error || !folder || data.offline} onClick={() => { if (folder && folder.path !== value) commit(folder.path); dismiss(); }}>{text.useFolder}</button>
        <button type="button" onClick={dismiss}>{text.cancel}</button>
      </footer>
    </dialog>, document.body,
  );
}

export function Path(props: WidgetProps) {
  const [open, setOpen] = useState(false);
  const browse = useRef<HTMLButtonElement>(null);
  return <div className="path-widget">
    <Box {...props} />
    <button ref={browse} type="button" className="nodrag" disabled={props.disabled} onKeyDown={(e) => e.stopPropagation()} onClick={() => setOpen(true)}>{text.browse}</button>
    {open && <Browser {...props} close={() => { setOpen(false); browse.current?.focus(); }} />}
  </div>;
}
