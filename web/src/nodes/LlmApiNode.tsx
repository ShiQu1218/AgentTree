import { useContext, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { callNode } from "../api";
import { BUILTIN_TYPES, type NodeData } from "../graph";
import { fieldLabel, text } from "../i18n";
import { buildCurlCommand, buildQrPayload, isInsecureRemote, staleDefaultModel, type LlmInfo, type QrMode } from "./llmApi";
import { QrCode } from "./QrCode";
import { ActionsContext } from "./Title";
import { hostControls, useViewer } from "../viewer";

const INFO_DEBOUNCE_MS = 150;
const COPY_FEEDBACK_MS = 2000;
const KEY_PLACEHOLDER = "YOUR_API_KEY";

const accessLabels: Record<string, string> = {
  tailnet: text.llmAccessTailnet,
  lan: text.llmAccessLan,
  cloudflare: text.llmAccessCloudflare,
  local: text.llmAccessLocal,
};

const endpointLabels: Record<string, string> = {
  local: text.llmEndpointLocal,
  tailnetIp: text.llmEndpointTailnetIp,
  tailnetDns: text.llmEndpointTailnetDns,
  tailscaleServe: text.llmEndpointTailscaleServe,
  lan: text.llmEndpointLan,
  public: text.llmEndpointPublic,
};

/** Keeps typing in the face from deleting or moving the node. */
function keep(e: KeyboardEvent) {
  e.stopPropagation();
}

/** Copies to the clipboard; the button says whether that worked, since browsers may refuse. */
function CopyButton({ value, label }: { value: string; label: string }) {
  const [outcome, setOutcome] = useState<"copied" | "failed" | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const finish = (next: "copied" | "failed") => {
    setOutcome(next);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setOutcome(null), COPY_FEEDBACK_MS);
  };
  // navigator.clipboard is missing outside secure contexts, so a throw counts as a refusal too.
  const copy = () => void Promise.resolve().then(() => navigator.clipboard.writeText(value)).then(() => finish("copied"), () => finish("failed"));
  return (
    <button type="button" className="nodrag" onClick={copy} onKeyDown={keep} aria-live="polite">
      {outcome === "copied" ? text.copied : outcome === "failed" ? text.llmCopyFailed : label}
    </button>
  );
}

/** A box that stores its value when focus leaves it or Enter is pressed. */
function CommitInput({ value, label, disabled, numeric, onCommit }: { value: string | number; label: string; disabled: boolean; numeric?: boolean; onCommit: (value: string | number) => void }) {
  const [draft, setDraft] = useState(String(value));
  useEffect(() => setDraft(String(value)), [value]);
  const commit = () => {
    const next = numeric ? Number(draft) : draft.trim();
    if (numeric && (draft.trim() === "" || !Number.isInteger(next))) return setDraft(String(value));
    if (next !== value) onCommit(next);
  };
  return (
    <input
      className="nodrag"
      aria-label={label}
      inputMode={numeric ? "numeric" : undefined}
      value={draft}
      disabled={disabled}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        keep(e);
        if (e.key === "Enter") e.currentTarget.blur();
      }}
    />
  );
}

function Hint({ text: hint, command }: { text: string; command?: string }) {
  return (
    <div className="llm-hint">
      <p className="sub">{hint}</p>
      {command && (
        <div className="llm-command">
          <code className="mono">{command}</code>
          <CopyButton value={command} label={text.copy} />
        </div>
      )}
    </div>
  );
}

function Hints({ info }: { info: LlmInfo }) {
  if (info.access === "tailnet") return info.tailscaleServeCmd ? <Hint text={text.llmHintTailnet} command={info.tailscaleServeCmd} /> : null;
  if (info.access === "lan") return <Hint text={text.llmHintLan} />;
  if (info.access === "cloudflare") {
    return (
      <>
        <Hint text={text.llmHintCloudflare} />
        {info.cloudflaredCmd && <Hint text={text.llmHintCloudflareCmd} command={info.cloudflaredCmd} />}
      </>
    );
  }
  return null;
}

function QrPanel({ url, apiKey }: { url: string; apiKey?: string }) {
  // The key stays out of the picture until the person asks for the pairing code.
  const [mode, setMode] = useState<QrMode>("url");
  const effective: QrMode = mode === "pairing" && apiKey ? "pairing" : "url";
  const modes: [QrMode, string][] = [["pairing", text.llmQrPairing], ["url", text.llmQrUrl]];
  return (
    <div className="llm-qr">
      <div className="llm-modes" role="group" aria-label={text.llmQrLabel}>
        {modes.map(([m, label]) => (
          <button key={m} type="button" className="nodrag" aria-pressed={effective === m} disabled={m === "pairing" && !apiKey} title={m === "pairing" && !apiKey ? text.llmKeyLocalOnly : undefined} onKeyDown={keep} onClick={() => setMode(m)}>{label}</button>
        ))}
      </div>
      <p className={effective === "pairing" ? "notice" : "sub"}>{effective === "pairing" ? text.llmQrPairingWarning : text.llmQrUrlNote}</p>
      <QrCode value={buildQrPayload(url, apiKey ?? "", effective)} label={text.llmQrLabel} />
    </div>
  );
}

function KeyRow({ data, info, onKey }: { data: NodeData; info: LlmInfo; onKey: (key: string) => void }) {
  const [shown, setShown] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState(false);
  const regenerate = async () => {
    setConfirming(false);
    try {
      onKey((await callNode<{ apiKey: string }>(data.machine.id, data.node.id, "regenerate")).apiKey);
      setError(false);
    } catch {
      setError(true);
    }
  };
  return (
    <div className="llm-key">
      <span>{text.llmApiKey}</span>
      <div className="llm-key-value">
        <input className="mono nodrag" readOnly aria-label={text.llmApiKey} type={shown ? "text" : "password"} value={info.apiKey ?? ""} onKeyDown={keep} />
        <button type="button" className="nodrag" aria-pressed={shown} onKeyDown={keep} onClick={() => setShown(!shown)}>{shown ? text.llmHideKey : text.llmShowKey}</button>
      </div>
      <div className="llm-key-actions">
        {confirming ? (
          <>
            <button type="button" className="nodrag danger" onKeyDown={keep} onClick={() => void regenerate()}>{text.llmRegenerateConfirm}</button>
            <button type="button" className="nodrag" onKeyDown={keep} onClick={() => setConfirming(false)}>{text.cancel}</button>
            <p className="notice">{text.llmRegenerateWarning}</p>
          </>
        ) : (
          <button type="button" className="nodrag" disabled={data.offline} onKeyDown={keep} onClick={() => setConfirming(true)}>{text.llmRegenerate}</button>
        )}
      </div>
      {error && <p className="notice" role="alert">{text.llmRegenerateFailed}</p>}
    </div>
  );
}

/** The body of an llm-api node: where to reach it, what it serves, and how to connect a client. */
export function LlmApiFace({ data }: { data: NodeData }) {
  const { setField } = useContext(ActionsContext);
  const { machine, node, offline } = data;
  // Exposure settings and the key belong to the computer's own canvas; peers may only pick the default model.
  const own = hostControls(machine, useViewer()) && !offline;
  const defs = data.type?.fields ?? BUILTIN_TYPES["llm-api"].fields ?? [];
  const value = (name: string) => node.fields[name] ?? defs.find((f) => f.name === name)?.default;
  const set = (name: string, next: unknown) => setField(machine.id, node.id, name, next);

  const [info, setInfo] = useState<LlmInfo>();
  const [infoFailed, setInfoFailed] = useState(false);
  const [pickedUrl, setPickedUrl] = useState("");
  const [qrOpen, setQrOpen] = useState(false);
  const sequence = useRef(0);
  // Anything that can change the answer: settings, wires, and the node's live state.
  const changes = JSON.stringify([node.fields, node.inputs, data.state]);
  useEffect(() => {
    if (offline) return;
    const mine = ++sequence.current;
    const timer = window.setTimeout(() => {
      callNode<LlmInfo>(machine.id, node.id, "info").then(
        (next) => { if (sequence.current === mine) { setInfo(next); setInfoFailed(false); } },
        () => { if (sequence.current === mine) setInfoFailed(true); },
      );
    }, INFO_DEBOUNCE_MS);
    return () => { window.clearTimeout(timer); sequence.current++; };
  }, [machine.id, node.id, offline, changes]);

  const url = info ? (info.endpoints.find((e) => e.url === pickedUrl)?.url ?? info.primaryUrl) : "";
  const models = info?.models ?? [];
  const stale = info ? staleDefaultModel(value("defaultModel"), models) : false;
  const canPickModel = !offline && (models.length > 1 || stale);
  const apiKey = own ? info?.apiKey : undefined;
  const enabledLabel = fieldLabel({ name: "enabled", label: "Enabled" });
  // The shown command never carries the key; only the copied one does, so the Show/Hide mask is not bypassed.
  const curlShown = url ? buildCurlCommand(url, KEY_PLACEHOLDER, "default") : "";
  const curlCopied = url ? buildCurlCommand(url, apiKey ?? KEY_PLACEHOLDER, "default") : "";

  return (
    <div className="llm-api nodrag" onKeyDown={keep}>
      <div className="llm-head">
        <label title={own ? undefined : text.llmLocalOnly}>
          <input type="checkbox" aria-label={enabledLabel} checked={value("enabled") === true} disabled={!own} onChange={(e) => set("enabled", e.target.checked)} />
          {enabledLabel}
        </label>
        <span className="llm-badge">{accessLabels[info?.access ?? String(value("access"))] ?? String(value("access"))}</span>
        <span className="llm-running"><span className={`dot${info?.running ? " online" : ""}`} aria-hidden="true" />{info?.running ? text.llmRunning : text.llmStopped}</span>
      </div>
      {(info?.error || infoFailed) && <p className="notice" role="alert">{info?.error ?? text.llmInfoFailed}</p>}

      <div className="llm-endpoint">
        {info && info.endpoints.length > 1 && (
          <select className="nodrag" aria-label={text.llmEndpoint} value={url} onChange={(e) => setPickedUrl(e.target.value)} onKeyDown={keep}>
            {info.endpoints.map((e) => <option key={e.url} value={e.url}>{endpointLabels[e.kind] ?? e.label}</option>)}
          </select>
        )}
        {url ? (
          <div className="llm-command">
            <code className="mono llm-url" data-testid="llm-url" title={url}>{url}</code>
            <CopyButton value={url} label={text.llmCopyUrl} />
          </div>
        ) : <p className="sub">{text.llmNoUrl}</p>}
        {isInsecureRemote(url) && <p className="notice">{text.llmHttpWarning}</p>}
      </div>

      <div className="llm-models">
        <span className="sub">{text.llmModels}</span>
        {models.length === 0 && <p className="sub">{text.llmNoModels}</p>}
        {stale && <p className="notice" role="alert">{text.llmDefaultMissing.replace("{id}", String(value("defaultModel")))}</p>}
        <ul>
          {models.map((m) => (
            <li key={m.id}>
              <button type="button" className="nodrag llm-model" aria-pressed={m.default} disabled={!canPickModel} title={canPickModel ? text.llmSetDefault : undefined} onKeyDown={keep} onClick={() => set("defaultModel", m.id)}>
                <span className={`dot${m.online ? " online" : ""}`} role="img" aria-label={m.online ? text.llmModelOnline : text.llmModelOffline} />
                <span className="mono">{m.id}</span>
                {m.default && <span className="llm-badge">{text.llmDefaultBadge}</span>}
              </button>
            </li>
          ))}
        </ul>
      </div>

      <div className="node-actions llm-actions">
        {apiKey ? <CopyButton value={apiKey} label={text.llmCopyKey} /> : info && <p className="sub">{text.llmKeyLocalOnly}</p>}
        <button type="button" className="nodrag" aria-expanded={qrOpen} disabled={!url} onKeyDown={keep} onClick={() => setQrOpen(!qrOpen)}>{qrOpen ? text.llmHideQr : text.llmShowQr}</button>
      </div>
      {qrOpen && url && <QrPanel url={url} apiKey={apiKey} />}

      <details className="llm-settings nodrag" onKeyDown={keep}>
        <summary>{text.llmSettings}</summary>
        {!own && <p className="sub">{text.llmLocalOnly}</p>}
        <div className="llm-form">
          <label>{text.llmAccess}
            <select className="nodrag" aria-label={text.llmAccess} value={String(value("access"))} disabled={!own} onChange={(e) => set("access", e.target.value)}>
              {Object.entries(accessLabels).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
            </select>
          </label>
          <label>{text.llmPort}<CommitInput numeric label={text.llmPort} value={Number(value("port"))} disabled={!own} onCommit={(next) => set("port", next)} /></label>
          <label>{text.llmPublicUrl}<CommitInput label={text.llmPublicUrl} value={String(value("publicUrl") ?? "")} disabled={!own} onCommit={(next) => set("publicUrl", next)} /></label>
          <label className="llm-check"><input type="checkbox" aria-label={text.llmAllowCors} checked={value("allowCors") === true} disabled={!own} onChange={(e) => set("allowCors", e.target.checked)} />{text.llmAllowCors}</label>
          {apiKey && info && <KeyRow data={data} info={info} onKey={(key) => setInfo((prev) => prev && { ...prev, apiKey: key })} />}
        </div>
        {(info || curlShown) && (
          <div className="llm-setup">
            {info && <Hints info={info} />}
            {curlShown && (
              <div className="llm-hint">
                <p className="sub">{text.llmCurl}</p>
                <div className="llm-command">
                  <code className="mono llm-curl">{curlShown}</code>
                  <CopyButton value={curlCopied} label={text.llmCopyCommand} />
                </div>
              </div>
            )}
          </div>
        )}
      </details>
    </div>
  );
}
