import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { callNode, type Folder } from "../api";
import { DialogHeader } from "../DialogHeader";
import { text } from "../i18n";
import type { WidgetProps } from "./Fields";
import { Box } from "./Box";

interface FolderBrowserProps {
  initialPath: string;
  disabled: boolean;
  browse: (path: string) => Promise<Folder>;
  onSelect: (path: string) => void;
  close: () => void;
}

export function FolderBrowser({ initialPath, disabled, browse, onSelect, close }: FolderBrowserProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [path, setPath] = useState(initialPath);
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
    browse(path).then((result) => {
      if (!result || typeof result.path !== "string" || !(result.parent === null || typeof result.parent === "string") || !Array.isArray(result.entries) || result.entries.some((entry) => !entry || typeof entry.name !== "string" || typeof entry.dir !== "boolean")) throw new Error();
      if (active) setFolder(result);
    }).catch(() => { if (active) setError(true); }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [path, browse]);
  return createPortal(
    <dialog ref={dialog} className="folder-dialog nodrag nowheel" aria-labelledby="folder-dialog-title" onCancel={(e) => { e.preventDefault(); dismiss(); }} onKeyDown={(e) => {
      e.stopPropagation();
      if (e.key !== "Tab") return;
      const buttons = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>("button:not(:disabled)"));
      const first = buttons[0];
      const last = buttons[buttons.length - 1];
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last?.focus(); }
      if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first?.focus(); }
    }}>
      <DialogHeader id="folder-dialog-title" title={text.browse} description={folder?.path ?? path} onClose={dismiss} />
      {loading ? <p role="status">{text.loading}</p> : error ? <>
        <p role="alert">{text.browseFailed}</p>
        {/* The saved folder may be gone; without this only Cancel would work. */}
        {path !== "" && <button type="button" onClick={() => setPath("")}>{text.browseFromTop}</button>}
      </> : folder && <>
        <button type="button" disabled={!folder.parent || folder.parent === folder.path} onClick={() => setPath(folder.parent!)}>{text.parentFolder}</button>
        <div className="folder-list nowheel">{folder.entries.filter((entry) => entry.dir).map((entry) => <button type="button" key={entry.name} onClick={() => setPath(folder.path === "/" && /^[a-z]:$/i.test(entry.name) ? `${entry.name}\\` : `${folder.path.replace(/[\\/]$/, "")}${/^(?:[a-z]:\\|\\\\)/i.test(folder.path) ? "\\" : "/"}${entry.name}`)}>{entry.name}</button>)}</div>
      </>}
      <footer className="sheet-foot">
        <button type="button" onClick={dismiss}>{text.cancel}</button>
        <button type="button" className="primary" disabled={loading || error || !folder || disabled} onClick={() => { if (folder) onSelect(folder.path); dismiss(); }}>{text.useFolder}</button>
      </footer>
    </dialog>, document.body,
  );
}

export function Path(props: WidgetProps) {
  const [open, setOpen] = useState(false);
  const browseButton = useRef<HTMLButtonElement>(null);
  const { data, value, disabled, commit } = props;
  const load = useCallback((p: string) => callNode<Folder>(data.machine.id, data.node.id, "browse", { path: p }), [data.machine.id, data.node.id]);
  return <div className="path-widget">
    <Box {...props} />
    <button ref={browseButton} type="button" className="nodrag" disabled={disabled} onKeyDown={(e) => e.stopPropagation()} onClick={() => setOpen(true)}>{text.browse}</button>
    {open && <FolderBrowser initialPath={typeof value === "string" ? value : ""} disabled={disabled} browse={load} onSelect={(selected) => { if (selected !== value) commit(selected); }} close={() => { setOpen(false); browseButton.current?.focus(); }} />}
  </div>;
}
