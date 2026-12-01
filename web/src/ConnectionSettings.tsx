import { useEffect, useRef, useState, type FormEvent } from "react";
import {
  ApiError,
  getCloudflareSettings,
  saveCloudflareSettings,
  type CloudflareConfig,
  type CloudflarePeer,
  type CloudflareSettingsResponse,
} from "./api";
import { text } from "./i18n";

function emptyConfig(): CloudflareConfig {
  return {
    teamDomain: "",
    audience: "",
    hostname: "",
    clientId: "",
    clientSecret: "",
    withoutTailscale: false,
    peers: [],
  };
}

function emptyPeer(): CloudflarePeer {
  return { machine: "", name: "", hostname: "", clientId: "" };
}

function failureMessage(reason: unknown): string {
  return reason instanceof ApiError && reason.message ? reason.message : text.requestFailed;
}

/**
 * Saving needs a successful load: a failed or unreadable load leaves the form disabled,
 * and saving it would delete the existing cloudflare.json.
 */
export function canSaveCloudflare(data: CloudflareSettingsResponse | undefined, enabled: boolean): boolean {
  return Boolean(data) && !(data?.error && !enabled);
}

/** Button and modal dialog for Machine ID inspection and optional Cloudflare Tunnel setup. */
export function ConnectionSettings() {
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  const [savedNotice, setSavedNotice] = useState("");
  const [data, setData] = useState<CloudflareSettingsResponse>();
  const [enabled, setEnabled] = useState(false);
  const [secretSet, setSecretSet] = useState(false);
  const [config, setConfig] = useState<CloudflareConfig>(emptyConfig);
  const dialog = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    if (open) dialog.current?.showModal();
    else dialog.current?.close();
  }, [open]);

  useEffect(() => {
    if (!open) return;
    let active = true;
    setLoading(true);
    setError("");
    setData(undefined);
    void getCloudflareSettings()
      .then((res) => {
        if (!active) return;
        setData(res);
        setEnabled(res.configured);
        setSecretSet(res.secretSet);
        setConfig(res.config ? { ...res.config, clientSecret: "", peers: res.config.peers ?? [] } : emptyConfig());
        if (res.error) setError(res.error);
      })
      .catch((reason: unknown) => {
        if (active) setError(failureMessage(reason));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => { active = false; };
  }, [open]);

  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(timer);
  }, [copied]);

  const copyMachineId = async () => {
    if (!data?.machine) return;
    try {
      await navigator.clipboard?.writeText(data.machine);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  const updatePeer = (index: number, patch: Partial<CloudflarePeer>) => {
    setConfig((cur) => ({
      ...cur,
      peers: cur.peers.map((peer, i) => (i === index ? { ...peer, ...patch } : peer)),
    }));
  };

  const removePeer = (index: number) => {
    setConfig((cur) => ({
      ...cur,
      peers: cur.peers.filter((_, i) => i !== index),
    }));
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!canSaveCloudflare(data, enabled)) return;
    setBusy(true);
    setError("");
    setSavedNotice("");
    try {
      const saved = await saveCloudflareSettings(enabled, enabled ? config : undefined);
      setData(saved);
      setEnabled(saved.configured);
      setSecretSet(saved.secretSet);
      setConfig(saved.config ? { ...saved.config, clientSecret: "", peers: saved.config.peers ?? [] } : emptyConfig());
      setSavedNotice(text.cloudflareSavedRestart);
    } catch (reason) {
      setError(failureMessage(reason));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <button
        type="button"
        className="connection-button"
        onClick={() => { setOpen(true); setError(""); setSavedNotice(""); setCopied(false); }}
      >
        {text.connectionSettings}
      </button>
      <dialog
        ref={dialog}
        className="plugins-panel connection-panel"
        aria-labelledby="connection-title"
        onCancel={(e) => { if (busy) e.preventDefault(); }}
        onClose={() => setOpen(false)}
      >
        <h2 id="connection-title">{text.connectionSettings}</h2>
        <div className="connection-machine">
          <label htmlFor="connection-machine-id">{text.machineId}</label>
          <div className="path-widget">
            <input id="connection-machine-id" type="text" readOnly value={data?.machine ?? ""} className="mono" />
            <button type="button" disabled={!data?.machine} onClick={() => void copyMachineId()}>
              {copied ? text.copied : text.copy}
            </button>
          </div>
        </div>
        <form onSubmit={(e) => void submit(e)}>
          <h3>{text.cloudflareTitle}</h3>
          <p className="sub">{text.cloudflareHelp}</p>
          <label className="checkbox-row">
            <input
              type="checkbox"
              checked={enabled}
              disabled={busy || loading || !data}
              onChange={(e) => setEnabled(e.target.checked)}
            />
            {text.cloudflareEnable}
          </label>
          {enabled && (
            <>
              <label className="checkbox-row">
                <input
                  type="checkbox"
                  checked={config.withoutTailscale}
                  disabled={busy || loading}
                  onChange={(e) => setConfig((cur) => ({ ...cur, withoutTailscale: e.target.checked }))}
                />
                {text.cloudflareWithoutTailscale}
              </label>
              <label>
                {text.cloudflareTeamDomain}
                <input
                  type="text"
                  required
                  disabled={busy || loading}
                  value={config.teamDomain}
                  onChange={(e) => setConfig((cur) => ({ ...cur, teamDomain: e.target.value }))}
                />
              </label>
              <label>
                {text.cloudflareAudience}
                <input
                  type="text"
                  required
                  disabled={busy || loading}
                  value={config.audience}
                  onChange={(e) => setConfig((cur) => ({ ...cur, audience: e.target.value }))}
                />
              </label>
              <label>
                {text.cloudflareHostname}
                <input
                  type="text"
                  required
                  disabled={busy || loading}
                  value={config.hostname}
                  onChange={(e) => setConfig((cur) => ({ ...cur, hostname: e.target.value }))}
                />
              </label>
              <label>
                {text.cloudflareClientId}
                <input
                  type="text"
                  required
                  disabled={busy || loading}
                  value={config.clientId}
                  onChange={(e) => setConfig((cur) => ({ ...cur, clientId: e.target.value }))}
                />
              </label>
              <label>
                {text.cloudflareClientSecret}
                <input
                  type="password"
                  required={!secretSet}
                  placeholder={secretSet ? text.secretSaved : ""}
                  disabled={busy || loading}
                  value={config.clientSecret}
                  onChange={(e) => setConfig((cur) => ({ ...cur, clientSecret: e.target.value }))}
                />
              </label>
              <h4>{text.cloudflarePeers}</h4>
              {config.peers.map((peer, index) => (
                <fieldset className="peer-card" key={index}>
                  <label>
                    {text.cloudflarePeerMachine}
                    <input
                      type="text"
                      required
                      disabled={busy || loading}
                      value={peer.machine}
                      onChange={(e) => updatePeer(index, { machine: e.target.value })}
                    />
                  </label>
                  <label>
                    {text.cloudflarePeerName}
                    <input
                      type="text"
                      disabled={busy || loading}
                      value={peer.name}
                      onChange={(e) => updatePeer(index, { name: e.target.value })}
                    />
                  </label>
                  <label>
                    {text.cloudflarePeerHostname}
                    <input
                      type="text"
                      required
                      disabled={busy || loading}
                      value={peer.hostname}
                      onChange={(e) => updatePeer(index, { hostname: e.target.value })}
                    />
                  </label>
                  <label>
                    {text.cloudflarePeerClientId}
                    <input
                      type="text"
                      disabled={busy || loading}
                      value={peer.clientId}
                      onChange={(e) => updatePeer(index, { clientId: e.target.value })}
                    />
                  </label>
                  <button type="button" disabled={busy || loading} onClick={() => removePeer(index)}>
                    {text.cloudflareRemovePeer}
                  </button>
                </fieldset>
              ))}
              <button
                type="button"
                disabled={busy || loading}
                onClick={() => setConfig((cur) => ({ ...cur, peers: [...cur.peers, emptyPeer()] }))}
              >
                {text.cloudflareAddPeer}
              </button>
            </>
          )}
          <div className="connection-actions">
            <button type="submit" disabled={busy || loading || !canSaveCloudflare(data, enabled)}>{text.save}</button>
            <button type="button" disabled={busy} onClick={() => setOpen(false)}>{text.dismiss}</button>
          </div>
        </form>
        {loading && <p role="status">{text.loading}</p>}
        {savedNotice && <p className="notice" role="status">{savedNotice}</p>}
        {error && <p role="alert">{error}</p>}
      </dialog>
    </>
  );
}
