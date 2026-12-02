import { useEffect, useRef, useState } from "react";
import { elevation, type ElevationStatus } from "../api";
import { text } from "../i18n";

const POLL_MS = 2000;
// Long enough to approve a UAC prompt and restart the daemon, short enough that a declined prompt frees the switch soon.
const WAIT_MS = 30_000;

/** Whether the daemon reports the administrator mode that was asked for, both registered and running. */
export function elevationSettled(status: ElevationStatus, wanted: boolean): boolean {
  return status.enabled === wanted && status.running === wanted;
}

/** The Windows administrator-mode switch, shown only on this computer's loopback canvas. */
export function ElevationSetting() {
  const [status, setStatus] = useState<ElevationStatus>();
  const [wanted, setWanted] = useState<boolean>();
  const [unchanged, setUnchanged] = useState(false);
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => {
    let active = true;
    void elevation().then((s) => { if (active) setStatus(s); }).catch(() => {});
    return () => { active = false; window.clearTimeout(timer.current); };
  }, []);

  if (!status?.supported) return null;

  const wait = (target: boolean, deadline: number) => {
    timer.current = window.setTimeout(() => {
      // The daemon restarts during the change, so failed reads are expected until it is back.
      void elevation()
        .then((s) => {
          setStatus(s);
          if (elevationSettled(s, target)) { setWanted(undefined); return; }
          throw new Error("pending");
        })
        .catch(() => {
          if (Date.now() < deadline) { wait(target, deadline); return; }
          setWanted(undefined);
          setUnchanged(true);
        });
    }, POLL_MS);
  };

  const change = (target: boolean) => {
    setWanted(target);
    setUnchanged(false);
    void elevation(target)
      .then(() => wait(target, Date.now() + WAIT_MS))
      .catch(() => { setWanted(undefined); setUnchanged(true); });
  };

  const pending = wanted !== undefined;
  return <div className="screen-setting nodrag" onKeyDown={(e) => e.stopPropagation()}>
    <label>
      <input type="checkbox" checked={pending ? wanted : status.enabled} disabled={pending} onChange={(e) => change(e.target.checked)} />
      {text.elevationToggle}
    </label>
    <p className="sub">{status.running ? text.elevationRunning : text.elevationNotRunning}</p>
    <p className="sub">{text.elevationHelp}</p>
    {pending && <p className="notice" role="status">{text.elevationPending}</p>}
    {unchanged && <p role="alert">{text.elevationUnchanged}</p>}
  </div>;
}
