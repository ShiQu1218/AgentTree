import { useStore } from "@xyflow/react";
import { useContext, useEffect, useRef, useState } from "react";
import { ApiError, callNode } from "../api";
import type { NodeData } from "../graph";
import { text } from "../i18n";
import { ActionsContext } from "./Title";
import { frameData, frameMessage, frameUpdate, validFieldValue } from "./pluginUI";

export function PluginFrame({ data }: { data: NodeData }) {
  const iframe = useRef<HTMLIFrameElement>(null);
  const ready = useRef(false);
  const actions = useContext(ActionsContext);
  const [size, setSize] = useState({ width: 240, height: 180 });
  const [theme, setTheme] = useState<"dark" | "light">(() => matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
  const current = useRef({ data, theme, actions });
  const lastSent = useRef<string>(undefined);
  current.current.actions = actions;
  const interacting = useStore((s) => s.paneDragging || s.connection.inProgress || s.nodes.some((n) => n.dragging));

  useEffect(() => {
    const query = matchMedia("(prefers-color-scheme: dark)");
    const change = () => setTheme(query.matches ? "dark" : "light");
    query.addEventListener("change", change);
    return () => query.removeEventListener("change", change);
  }, []);

  useEffect(() => {
    current.current = { ...current.current, data, theme };
    if (!ready.current) return;
    const update = frameUpdate(lastSent.current, data, theme);
    if (!update) return;
    lastSent.current = update.serialized;
    iframe.current?.contentWindow?.postMessage({ agenttree: 1, type: "update", ...update.payload }, "*");
  }, [data, theme]);

  useEffect(() => {
    const frame = iframe.current;
    const send = (message: object) => frame?.contentWindow?.postMessage({ agenttree: 1, ...message }, "*");
    const pending = new Set<string>();
    let active = true;
    const receive = (event: MessageEvent) => {
      if (!frame?.contentWindow || event.source !== frame.contentWindow) return;
      const message = frameMessage(event.data);
      if (!message) return;
      const { data, theme, actions } = current.current;
      if (message.type === "ready") {
        ready.current = true;
        const payload = frameData(data, theme);
        lastSent.current = JSON.stringify(payload);
        send({ type: "init", ...payload });
      } else if (!ready.current) {
        return;
      } else if (message.type === "resize") {
        setSize({ width: Math.round(Math.max(120, Math.min(800, message.width))), height: Math.round(Math.max(120, Math.min(800, message.height))) });
      } else if (!data.offline && message.type === "setField") {
        const field = data.type?.fields?.find((f) => f.name === message.name);
        if (field && validFieldValue(field, message.value)) actions.setField(data.machine.id, data.node.id, field.name, message.value);
      } else if (message.type === "call" && !pending.has(message.requestId)) {
        if (data.offline || pending.size >= 16) {
          send({ type: "result", requestId: message.requestId, ok: false, error: data.offline ? text.offline : text.pluginBusy });
          return;
        }
        pending.add(message.requestId);
        void callNode(data.machine.id, data.node.id, message.name, message.args).then(
          (value) => { if (active) send({ type: "result", requestId: message.requestId, ok: true, value }); },
          (error: unknown) => { if (active) send({ type: "result", requestId: message.requestId, ok: false, error: error instanceof ApiError && error.message ? error.message : text.requestFailed }); },
        ).finally(() => pending.delete(message.requestId));
      }
    };
    window.addEventListener("message", receive);
    return () => { active = false; window.removeEventListener("message", receive); };
  }, []);

  const src = `/api/v1/m/${encodeURIComponent(data.machine.id)}/plugins/${encodeURIComponent(data.type?.plugin ?? "")}/ui/index.html`;
  return <iframe ref={iframe} title={`${text.pluginUI}: ${data.node.title}`} className="plugin-frame nodrag nowheel" sandbox="allow-scripts" src={src} style={{ ...size, pointerEvents: interacting ? "none" : undefined }} onKeyDown={(e) => e.stopPropagation()} />;
}
