import type { NodeData } from "../graph";
import { errorText, text } from "../i18n";
import { useContext, useEffect, useRef, useState } from "react";
import { accessSettings, browseLocal, screenSettings, type AccessSettings } from "../api";
import { FolderBrowser } from "./Path";
import { ElevationSetting } from "./ElevationSetting";
import { lastSeenAgo } from "../lastSeen";
import { ActionsContext } from "./Title";
import { hostControls, useViewer } from "../viewer";

function parseFolders(raw: string): string[] {
  return raw.split("\n").map((p) => p.trim()).filter(Boolean);
}

function AccessSetting({ data }: { data: NodeData }) {
  const [settings, setSettings] = useState<AccessSettings>();
  const [folders, setFolders] = useState("");
  const [busy, setBusy] = useState(false);
  const [browsing, setBrowsing] = useState(false);
  const [error, setError] = useState("");
  const viewer = useViewer();
  const saveSeq = useRef(0);
  // What the daemon last confirmed, shown again when a change is refused.
  const confirmed = useRef<AccessSettings>(undefined);
  // Save replies can arrive out of order; only a newer save may replace what is confirmed.
  const confirmedSeq = useRef(0);
  useEffect(() => {
    let active = true;
    void accessSettings(data.machine.id).then((s) => { if (active) { if (!confirmedSeq.current) confirmed.current = s; setSettings(s); setFolders(s.folders.join("\n")); } }).catch(() => {});
    return () => { active = false; };
  }, [data.machine.id]);
  if (!settings) return null;
  const editable = hostControls(data.machine, viewer) && !data.offline;
  const save = (next: AccessSettings, { lock, syncFolders }: { lock: boolean; syncFolders: boolean }) => {
    const seq = ++saveSeq.current;
    if (lock) setBusy(true);
    setError("");
    void accessSettings(data.machine.id, next)
      .then((saved) => {
        if (seq > confirmedSeq.current) { confirmedSeq.current = seq; confirmed.current = saved; }
        if (seq !== saveSeq.current) return;
        setSettings(saved);
        if (syncFolders) setFolders(saved.folders.join("\n"));
      })
      .catch((reason) => {
        if (seq !== saveSeq.current) return;
        setError(errorText(reason));
        if (confirmed.current) setSettings(confirmed.current);
      })
      .finally(() => { if (lock) setBusy(false); });
  };
  return <div className="screen-setting nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <label>{text.allowAccess}<select aria-label={text.allowAccess} disabled={!editable || busy} value={settings.allowAccess} onChange={(e) => {
      const next = { ...settings, allowAccess: e.target.value as AccessSettings["allowAccess"] };
      setSettings(next);
      save({ ...next, folders: parseFolders(folders) }, { lock: false, syncFolders: false });
    }}>
      <option value="on">{text.on}</option><option value="folders">{text.foldersOnly}</option><option value="off">{text.off}</option>
    </select></label>
    <label><input type="checkbox" checked={settings.allowRemotePluginInstall} disabled={!editable || busy} onChange={(e) => {
      const next = { ...settings, allowRemotePluginInstall: e.target.checked };
      setSettings(next);
      save({ ...next, folders: parseFolders(folders) }, { lock: false, syncFolders: false });
    }} />{text.allowRemotePluginInstall}</label>
    {settings.allowAccess === "folders" && (
      <>
        <label>{text.allowedFolders}<textarea aria-label={text.allowedFolders} disabled={!editable || busy} value={folders} onChange={(e) => setFolders(e.target.value)} /></label>
        {/* On and Off save when picked; only typed folders wait for this. */}
        {editable && <button type="button" disabled={busy} onClick={() => {
          save({ ...settings, folders: parseFolders(folders) }, { lock: true, syncFolders: true });
        }}>{text.saveAccess}</button>}
        {editable && (
          <div className="path-widget">
            <button type="button" disabled={busy} onClick={() => setBrowsing(true)}>{text.addFolder}</button>
          </div>
        )}
        {browsing && editable && (
          <FolderBrowser
            initialPath=""
            disabled={busy}
            browse={browseLocal}
            onSelect={(chosen) => {
              const current = parseFolders(folders);
              const nextFolders = current.includes(chosen) ? current : [...current, chosen];
              setFolders(nextFolders.join("\n"));
              setBrowsing(false);
              save({ ...settings, folders: nextFolders }, { lock: true, syncFolders: true });
            }}
            close={() => setBrowsing(false)}
          />
        )}
      </>
    )}
    <p className="sub">{text.accessWarning}</p>
    {error && <p role="alert">{error}</p>}
  </div>;
}

function ScreenSetting() {
  const [settings, setSettings] = useState<{ allowScreenView: boolean; allowScreenControl: boolean; allowClipboard: boolean }>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    void screenSettings()
      .then((s) => {
        if (active) {
          setSettings({
            allowScreenView: Boolean(s.allowScreenView),
            allowScreenControl: Boolean(s.allowScreenControl),
            allowClipboard: Boolean(s.allowClipboard),
          });
        }
      })
      .catch(() => {});
    return () => { active = false; };
  }, []);
  if (!settings) return null;
  const update = (patch: Partial<typeof settings>) => {
    const prev = settings;
    const optimistic = { ...settings, ...patch };
    setSettings(optimistic);
    setBusy(true);
    setError("");
    void screenSettings(patch)
      .then((s) => {
        setSettings({
          allowScreenView: s.allowScreenView !== undefined ? Boolean(s.allowScreenView) : optimistic.allowScreenView,
          allowScreenControl: s.allowScreenControl !== undefined ? Boolean(s.allowScreenControl) : optimistic.allowScreenControl,
          allowClipboard: s.allowClipboard !== undefined ? Boolean(s.allowClipboard) : optimistic.allowClipboard,
        });
      })
      .catch((reason) => {
        setSettings(prev);
        setError(errorText(reason));
      })
      .finally(() => setBusy(false));
  };
  return <div className="screen-setting nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <label title={text.screenWarning}><input type="checkbox" checked={settings.allowScreenView} disabled={busy} onChange={(e) => update({ allowScreenView: e.target.checked })} />{text.allowScreenView}</label>
    <label><input type="checkbox" checked={settings.allowScreenControl} disabled={busy} onChange={(e) => update({ allowScreenControl: e.target.checked })} />{text.allowScreenControl}</label>
    <label><input type="checkbox" checked={settings.allowClipboard} disabled={busy} onChange={(e) => update({ allowClipboard: e.target.checked })} />{text.allowClipboard}</label>
    <p className="sub">{text.screenWarning}</p>
    {error && <p role="alert">{error}</p>}
  </div>;
}

const stateText = { online: text.online, offline: text.offline, incompatible: text.incompatible };
const MINUTE_MS = 60_000;

/** "last seen 5 minutes ago" for an offline computer, kept current while shown. */
function useLastSeen(machine: NodeData["machine"]): string | null {
  const [now, setNow] = useState(Date.now);
  const shown = machine.state === "offline" && Boolean(machine.lastSeen);
  useEffect(() => {
    if (!shown) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), MINUTE_MS);
    return () => clearInterval(timer);
  }, [shown]);
  const ago = shown ? lastSeenAgo(machine.lastSeen, now, document.documentElement.lang || navigator.language) : null;
  return ago && `${text.lastSeen} ${ago}`;
}

/** The line under a Computer node's title: which computer, its OS and whether it is reachable. */
export function ComputerMeta({ data }: { data: NodeData }) {
  const { machine, showDns, update } = data;
  const lastSeen = useLastSeen(machine);
  return (
    <>
      <p className="sub node-meta">
        {[machine.self ? text.thisComputer : null, machine.os, stateText[machine.state], lastSeen].filter(Boolean).join(" · ")}
      </p>
      {showDns && <p className="sub mono">{machine.dnsName}</p>}
      {update && <p className="notice">{update === "this" ? text.updateThis : text.updateThat}</p>}
    </>
  );
}

/** The body of a Computer node: the common actions, with permissions folded away. */
export function ComputerFace({ data }: { data: NodeData }) {
  const { machine, offline, node, type } = data;
  const { addFromOutput, canQuickSetupAgent, quickSetupAgent } = useContext(ActionsContext);
  const hostPort = type?.outputs?.find((p) => p.type === "host")?.name;
  const host = hostControls(machine, useViewer());
  return (
    <>
      {!offline && machine.state === "online" && (hostPort || canQuickSetupAgent?.(machine.id)) && (
        <div className="node-actions computer-actions nodrag" onKeyDown={(e) => e.stopPropagation()}>
          {hostPort && (
            <button
              type="button"
              onClick={(e) => {
                const rect = e.currentTarget.closest(".node")!.getBoundingClientRect();
                addFromOutput({ machine: machine.id, node: node.id, port: hostPort }, { x: rect.right + 12, y: rect.top });
              }}
            >
              {text.quickAdd}
            </button>
          )}
          {canQuickSetupAgent?.(machine.id) && (
            <button type="button" className="quick-action" onClick={() => void quickSetupAgent?.(machine.id)}>
              {text.quickAgent}
            </button>
          )}
        </div>
      )}
      {machine.state === "online" && (
        <details className="node-section nodrag" onKeyDown={(e) => e.stopPropagation()}>
          <summary>{text.sharingAccess}</summary>
          {host && <ScreenSetting />}
          {host && <ElevationSetting />}
          <AccessSetting data={data} />
        </details>
      )}
    </>
  );
}
