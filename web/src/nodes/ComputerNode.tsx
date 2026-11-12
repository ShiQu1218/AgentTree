import type { NodeData } from "../graph";
import { text } from "../i18n";
import { useEffect, useState } from "react";
import { accessSettings, screenSettings, type AccessSettings } from "../api";

function AccessSetting({ data }: { data: NodeData }) {
  const [settings, setSettings] = useState<AccessSettings>();
  const [folders, setFolders] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  useEffect(() => {
    let active = true;
    void accessSettings(data.machine.id).then((s) => { if (active) { setSettings(s); setFolders(s.folders.join("\n")); } }).catch(() => {});
    return () => { active = false; };
  }, [data.machine.id]);
  if (!settings) return null;
  const editable = data.machine.self && !data.offline;
  return <div className="screen-setting nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <label>{text.allowAccess}<select aria-label={text.allowAccess} disabled={!editable || busy} value={settings.allowAccess} onChange={(e) => setSettings({ ...settings, allowAccess: e.target.value as AccessSettings["allowAccess"] })}>
      <option value="on">{text.on}</option><option value="folders">{text.foldersOnly}</option><option value="off">{text.off}</option>
    </select></label>
    <label><input type="checkbox" checked={settings.allowRemotePluginInstall} disabled={!editable || busy} onChange={(e) => setSettings({ ...settings, allowRemotePluginInstall: e.target.checked })} />{text.allowRemotePluginInstall}</label>
    {settings.allowAccess === "folders" && <label>{text.allowedFolders}<textarea aria-label={text.allowedFolders} disabled={!editable || busy} value={folders} onChange={(e) => setFolders(e.target.value)} /></label>}
    <p className="sub">{text.accessWarning}</p>
    {editable && <button disabled={busy} onClick={() => {
      setBusy(true); setError(false);
      void accessSettings(data.machine.id, { ...settings, folders: folders.split("\n").map((p) => p.trim()).filter(Boolean) }).then(setSettings).catch(() => setError(true)).finally(() => setBusy(false));
    }}>{text.saveAccess}</button>}
    {error && <p role="alert">{text.requestFailed}</p>}
  </div>;
}

function ScreenSetting() {
  const [allowed, setAllowed] = useState<boolean>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  useEffect(() => { let active = true; void screenSettings().then((s) => { if (active) setAllowed(s.allowScreenView); }).catch(() => {}); return () => { active = false; }; }, []);
  if (allowed === undefined) return null;
  return <div className="screen-setting nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <label title={text.screenWarning}><input type="checkbox" checked={allowed} disabled={busy} onChange={(e) => {
      const next = e.target.checked;
      setAllowed(next);
      setBusy(true); setError(false);
      void screenSettings(next).then((s) => setAllowed(s.allowScreenView)).catch(() => { setAllowed(allowed); setError(true); }).finally(() => setBusy(false));
    }} />{text.allowScreenView}</label>
    <p className="sub">{text.screenWarning}</p>
    {error && <p role="alert">{text.requestFailed}</p>}
  </div>;
}

const stateText = { online: text.online, offline: text.offline, incompatible: text.incompatible };

/** The body of a Computer node. */
export function ComputerFace({ data }: { data: NodeData }) {
  const { machine, showDns, update } = data;
  return (
    <>
      <p className="sub">
        {[machine.self ? text.thisComputer : null, machine.os, stateText[machine.state]].filter(Boolean).join(" · ")}
      </p>
      {showDns && <p className="sub mono">{machine.dnsName}</p>}
      {update && <p className="notice">{update === "this" ? text.updateThis : text.updateThat}</p>}
      {machine.self && machine.state === "online" && <ScreenSetting />}
      {machine.state === "online" && <AccessSetting data={data} />}
    </>
  );
}
