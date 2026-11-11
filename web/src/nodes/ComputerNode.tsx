import type { NodeData } from "../graph";
import { text } from "../i18n";
import { useEffect, useState } from "react";
import { screenSettings } from "../api";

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
    </>
  );
}
