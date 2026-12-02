import { createContext, useEffect, useRef, useState, type ReactNode } from "react";
import { ApiError, installPlugin, listPlugins, uninstallPlugin, type PluginInfo, type PluginSource } from "./api";
import type { State } from "./graph";
import { DialogHeader } from "./DialogHeader";
import { text } from "./i18n";

export const PluginsContext = createContext<{ canInstall: (type: string) => boolean; installMissing: (machine: string, type: string) => void }>({ canInstall: () => false, installMissing: () => {} });

interface Pending extends PluginSource { machines: string[]; replace: boolean }

/** A repository address without its scheme and .git suffix; the full value stays in the row's tooltip. */
export function shortSource(url: string): string {
  return url.replace(/^[a-z]+:\/\//i, "").replace(/\.git$/, "").replace(/\/$/, "");
}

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
  // Whether the list request settled, so "no plugins" is not shown while it is still loading.
  const [listed, setListed] = useState(false);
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
    setListed(!selectedOnline);
    if (open && selected && selectedOnline) {
      listPlugins(selected).then((list) => { if (active) setInstalled(list); }).catch((reason: unknown) => { if (active) setListError(failure(reason)); }).finally(() => { if (active) setListed(true); });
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
      <dialog ref={dialog} className="sheet" aria-labelledby="plugins-title" onCancel={(e) => { if (busy) e.preventDefault(); }} onClose={() => { setOpen(false); setPending(null); }}>
        <DialogHeader id="plugins-title" title={text.plugins} description={text.pluginsHelp} disabled={busy} onClose={() => setOpen(false)} />
        <div className="sheet-body">
          {pending ? (
            <section className="sheet-section" aria-labelledby="plugins-confirm-title">
              <h3 id="plugins-confirm-title">{text.confirmInstall}</h3>
              <p className="warning">{text.pluginWarning}</p>
              <dl className="summary">
                <dt>{text.pluginURL}</dt><dd className="mono">{pending.url}</dd>
                <dt>{text.pluginCommit}</dt><dd className="mono">{pending.commit || text.pluginLatest}</dd>
                <dt>{text.pluginComputers}</dt><dd>{pending.machines.map((id) => state.machines[id]?.name || id).join(", ")}</dd>
              </dl>
            </section>
          ) : (
            <>
              <section className="sheet-section" aria-labelledby="plugins-installed-title">
                <div className="section-head">
                  <h3 id="plugins-installed-title">{text.pluginInstalled}</h3>
                  <label className="inline-field">{text.pluginComputer}<select value={selected} disabled={busy} onChange={(e) => { setMachine(e.target.value); setError(""); }}>{machines.map((m) => <option value={m.id} key={m.id}>{m.name} · {m.state === "online" ? text.online : text.offline}</option>)}</select></label>
                </div>
                {installed.length > 0 ? (
                  <ul className="plugin-list">{installed.map((p) => (
                    <li key={p.name} className="plugin-row">
                      <div className="plugin-main">
                        <p className="plugin-name"><strong>{p.name}</strong>{" "}{p.version && <span className="badge mono">{p.version}</span>}</p>
                        {p.source
                          ? <p className="plugin-source" title={`${p.source.url}\n${p.source.commit}`}><span>{shortSource(p.source.url)}</span> <span className="mono">@ {p.source.commit.slice(0, 7)}</span></p>
                          : <p className="plugin-source"><span>{text.pluginSourceMissing}</span></p>}
                        {p.error && <p role="alert">{p.error}</p>}
                      </div>
                      <div className="row-actions">
                        {p.source && <button type="button" disabled={busy} onClick={() => prepare([selected], { url: p.source!.url, commit: "" }, true)}>{text.updatePlugin}</button>}
                        <button type="button" className="danger" disabled={busy} onClick={() => { void remove(p.name); }}>{text.uninstallPlugin}</button>
                      </div>
                    </li>
                  ))}</ul>
                ) : !listError && listed && <p className="empty-note">{selectedOnline ? text.pluginsEmpty : text.pluginsOffline}</p>}
              </section>
              <section className="sheet-section" aria-labelledby="plugins-install-title">
                <h3 id="plugins-install-title">{text.pluginInstallTitle}</h3>
                <p className="section-help">{text.pluginInstallHelp}</p>
                <form onSubmit={(e) => { e.preventDefault(); prepare([selected]); }}>
                  <label>{text.pluginURL}<input type="url" required value={url} onChange={(e) => setURL(e.target.value)} placeholder="https://github.com/…" disabled={busy} /></label>
                  <label>{text.pluginCommit}<input className="mono" value={commit} onChange={(e) => setCommit(e.target.value)} placeholder={text.pluginLatest} disabled={busy} /></label>
                  <div className="form-actions">
                    <button type="button" disabled={busy || !url || online.length === 0} onClick={() => prepare([selected, ...online.map((m) => m.id).filter((id) => id !== selected)].filter((id) => state.machines[id]?.state === "online"))}>{text.installAllPlugins}</button>
                    <button className="primary" disabled={busy || !url || state.machines[selected]?.state !== "online"}>{text.installPlugin}</button>
                  </div>
                </form>
              </section>
            </>
          )}
          {busy && <p className="sheet-status" role="status">{text.pluginInstalling}</p>}
          {listError && <p className="sheet-error" role="alert">{listError}</p>}
          {error && <p className="sheet-error" role="alert">{error}</p>}
          <ul className="result-list" aria-live="polite">{Object.entries(results).map(([id, result]) => <li key={id}>{state.machines[id]?.name || id} · {result}</li>)}</ul>
        </div>
        {pending && (
          <footer className="sheet-foot">
            <button type="button" disabled={busy} onClick={() => setPending(null)}>{text.cancel}</button>
            <button type="button" className="primary" disabled={busy} onClick={() => { void confirm(); }}>{text.confirmInstall}</button>
          </footer>
        )}
      </dialog>
    </PluginsContext.Provider>
  );
}
