import { createContext, useEffect, useRef, useState, type ReactNode } from "react";
import { ApiError, installPlugin, listPlugins, uninstallPlugin, type PluginInfo, type PluginSource } from "./api";
import type { State } from "./graph";
import { text } from "./i18n";

export const PluginsContext = createContext<{ canInstall: (type: string) => boolean; installMissing: (machine: string, type: string) => void }>({ canInstall: () => false, installMissing: () => {} });

interface Pending extends PluginSource { machines: string[]; replace: boolean }

export function PluginControls({ state, toolbar, children }: { state: State; toolbar?: ReactNode; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [machine, setMachine] = useState("");
  const [installed, setInstalled] = useState<PluginInfo[]>([]);
  const [url, setURL] = useState("");
  const [commit, setCommit] = useState("");
  const [pending, setPending] = useState<Pending | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // Kept apart from error so a reload cannot hide the result of an action.
  const [listError, setListError] = useState("");
  const [results, setResults] = useState<Record<string, string>>({});
  const [revision, refresh] = useState(0);
  const dialog = useRef<HTMLDialogElement>(null);
  const machines = Object.values(state.machines);
  const selected = machine || machines.find((m) => m.self)?.id || machines[0]?.id || "";
  const online = machines.filter((m) => m.state === "online");
  const sourcesFor = (type: string) => online.filter((m) => state.types[m.id]?.[type]?.plugin);
  const failure = (reason: unknown) => reason instanceof ApiError && reason.message ? reason.message : text.requestFailed;

  useEffect(() => {
    if (open) dialog.current?.showModal();
    else dialog.current?.close();
  }, [open]);

  const selectedOnline = state.machines[selected]?.state === "online";
  useEffect(() => {
    let active = true;
    setInstalled([]);
    setListError("");
    if (open && selected && selectedOnline) {
      listPlugins(selected).then((list) => { if (active) setInstalled(list); }).catch((reason: unknown) => { if (active) setListError(failure(reason)); });
    }
    return () => { active = false; };
  }, [open, selected, revision, selectedOnline]);

  const prepare = (machines: string[], source = { url, commit }, replace = false) => {
    setError("");
    setResults({});
    setPending({ ...source, machines, replace });
  };

  const installMissing = async (target: string, type: string) => {
    setMachine(target);
    setOpen(true);
    setBusy(true);
    setError("");
    try {
      for (const source of sourcesFor(type)) {
        let list: PluginInfo[];
        try { list = await listPlugins(source.id); }
        catch { continue; }
        const plugin = list.find((p) => p.name === state.types[source.id]?.[type]?.plugin && p.types.includes(type) && p.source);
        if (plugin?.source) { prepare([target], plugin.source); return; }
      }
      setError(text.pluginSourceMissing);
    } catch (reason) { setError(failure(reason)); }
    finally { setBusy(false); }
  };

  const confirm = async () => {
    if (!pending || busy) return;
    setBusy(true);
    const request = pending;
    let pinned = request.commit;
    for (const [index, id] of request.machines.entries()) {
      try {
        const info = await installPlugin(id, { url: request.url, commit: pinned }, request.replace);
        if (!info.source?.commit) throw new Error("Missing resolved commit");
        pinned = info.source.commit;
        setResults((previous) => ({ ...previous, [id]: `${text.pluginInstalled} ${pinned}` }));
      } catch (reason) {
        setResults((previous) => ({ ...previous, [id]: failure(reason) }));
        // The first install must resolve a commit before any other computer runs it.
        if (!pinned) {
          setResults((previous) => ({ ...previous, ...Object.fromEntries(request.machines.slice(index + 1).map((remaining) => [remaining, text.pluginInstallSkipped])) }));
          break;
        }
      }
    }
    setBusy(false);
    setPending(null);
    refresh((n) => n + 1);
  };

  const remove = async (name: string) => {
    setBusy(true);
    setError("");
    try { await uninstallPlugin(selected, name); refresh((n) => n + 1); }
    catch (reason) { setError(failure(reason)); }
    finally { setBusy(false); }
  };

  return (
    <PluginsContext.Provider value={{ canInstall: (type) => sourcesFor(type).length > 0, installMissing: (target, type) => { void installMissing(target, type); } }}>
      {children}
      <div className="top-actions">
        {toolbar}
        <button type="button" className="plugins-button" onClick={() => { setOpen(true); setError(""); }}>{text.plugins}</button>
      </div>
      <dialog ref={dialog} className="plugins-panel" aria-labelledby="plugins-title" onCancel={(e) => { if (busy) e.preventDefault(); }} onClose={() => { setOpen(false); setPending(null); }}>
        <h2 id="plugins-title">{text.plugins}</h2>
        {pending ? (
          <section aria-label={text.confirmInstall}>
            <p>{text.pluginWarning}</p>
            <dl>
              <dt>{text.pluginURL}</dt><dd>{pending.url}</dd>
              <dt>{text.pluginCommit}</dt><dd>{pending.commit || text.pluginLatest}</dd>
              <dt>{text.pluginComputers}</dt><dd>{pending.machines.map((id) => state.machines[id]?.name || id).join(", ")}</dd>
            </dl>
            <button type="button" disabled={busy} onClick={() => { void confirm(); }}>{text.confirmInstall}</button>
            <button type="button" disabled={busy} onClick={() => setPending(null)}>{text.cancel}</button>
          </section>
        ) : (
          <>
            <label>{text.pluginComputers}<select value={selected} disabled={busy} onChange={(e) => { setMachine(e.target.value); setError(""); }}>{machines.map((m) => <option value={m.id} key={m.id}>{m.name} · {m.state === "online" ? text.online : text.offline}</option>)}</select></label>
            <ul>{installed.map((p) => (
              <li key={p.name}>
                <strong>{p.name} {p.version}</strong>
                <p>{p.source ? `${p.source.url}\n${p.source.commit}` : text.pluginSourceMissing}</p>
                {p.error && <p role="alert">{p.error}</p>}
                {p.source && <button type="button" disabled={busy} onClick={() => prepare([selected], { url: p.source!.url, commit: "" }, true)}>{text.updatePlugin}</button>}
                <button type="button" disabled={busy} onClick={() => { void remove(p.name); }}>{text.uninstallPlugin}</button>
              </li>
            ))}</ul>
            <form onSubmit={(e) => { e.preventDefault(); prepare([selected]); }}>
              <label>{text.pluginURL}<input type="url" required value={url} onChange={(e) => setURL(e.target.value)} disabled={busy} /></label>
              <label>{text.pluginCommit}<input value={commit} onChange={(e) => setCommit(e.target.value)} placeholder={text.pluginLatest} disabled={busy} /></label>
              <button disabled={busy || !url || state.machines[selected]?.state !== "online"}>{text.installPlugin}</button>
              <button type="button" disabled={busy || !url || online.length === 0} onClick={() => prepare([selected, ...online.map((m) => m.id).filter((id) => id !== selected)].filter((id) => state.machines[id]?.state === "online"))}>{text.installAllPlugins}</button>
            </form>
          </>
        )}
        {busy && <p role="status">{text.pluginInstalling}</p>}
        {listError && <p role="alert">{listError}</p>}
        {error && <p role="alert">{error}</p>}
        <ul aria-live="polite">{Object.entries(results).map(([id, result]) => <li key={id}>{state.machines[id]?.name || id} · {result}</li>)}</ul>
        <button type="button" disabled={busy} onClick={() => setOpen(false)}>{text.dismiss}</button>
      </dialog>
    </PluginsContext.Provider>
  );
}
