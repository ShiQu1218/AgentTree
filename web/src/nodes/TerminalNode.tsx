import { useEffect, useRef, useState } from "react";
import { useStore } from "@xyflow/react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import type { NodeData } from "../graph";
import { text } from "../i18n";
import { sessionOffer } from "./terminalSession";
import { ACCESSORY_KEYS, applyModifiers, keySequence, type AccessoryKey, type Modifiers } from "./terminalKeys";

/**
 * Named fonts first: the bare "monospace" family can resolve to a CJK font such as
 * MingLiU, and xterm sizes its cells from a canvas measurement that may resolve it
 * differently than the page, which spreads the letters apart. CJK glyphs fall back
 * to the later fonts.
 */
const TERMINAL_FONT = 'Consolas, "Cascadia Mono", "SF Mono", Menlo, "DejaVu Sans Mono", "Liberation Mono", "Microsoft JhengHei", "PingFang TC", "Noto Sans Mono CJK TC", monospace';

const FONT_SIZE = 13;
/**
 * FitAddon subtracts xterm's scrollbar width from the columns, but that scrollbar overlays the
 * text, which left an empty strip with the slider at the right edge. The host is this much wider
 * than the screen, so the columns fill the node and the scrollbar is clipped; the wheel still scrolls.
 */
const SCROLLBAR_WIDTH = 14;
const CARET_KEYS = new Set(["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown"]);
const NO_MODIFIERS: Modifiers = { ctrl: false, alt: false };
const KEY_LABELS: Record<AccessoryKey, string> = { Escape: "Esc", Tab: "Tab", CtrlC: "^C", ArrowLeft: "←", ArrowDown: "↓", ArrowUp: "↑", ArrowRight: "→" };

export function TerminalFace({ data }: { data: NodeData }) {
  const target = sessionOffer(data.session);
  const machine = target?.machine;
  const sessionId = target?.sessionId;
  const generation = target?.generation;
  const container = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal>(null);
  const [status, setStatus] = useState(text.terminalNotStarted);
  // Ctrl and Alt latch for the next typed character, since a soft keyboard has neither.
  const [mods, setMods] = useState<Modifiers>(NO_MODIFIERS);
  const modsRef = useRef(mods);
  modsRef.current = mods;
  const sendRef = useRef<(value: string) => void>(() => {});
  // xterm maps the pointer with unscaled cell sizes, so it breaks under the canvas zoom transform.
  // Render at the zoomed font size and undo the transform, so xterm sees a 1:1 layout.
  const zoom = useStore((s) => s.transform[2]);
  const zoomRef = useRef(zoom);
  zoomRef.current = zoom;

  useEffect(() => {
    if (termRef.current) termRef.current.options.fontSize = FONT_SIZE * zoom;
  }, [zoom]);

  useEffect(() => {
    if (!machine || !sessionId || !container.current || data.offline) {
      setStatus(text.terminalNotStarted);
      return;
    }
    const term = new Terminal({ fontFamily: TERMINAL_FONT, fontSize: FONT_SIZE * zoomRef.current, scrollback: 5000, screenReaderMode: true });
    termRef.current = term;
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(container.current);
    term.textarea?.setAttribute("aria-label", text.terminal);
    term.textarea?.setAttribute("aria-description", text.terminalLeaveHint);
    term.attachCustomKeyEventHandler((event) => {
      if (event.key === "F6" && event.ctrlKey && event.shiftKey) {
        event.preventDefault();
        event.stopPropagation();
        container.current?.closest<HTMLElement>(".react-flow__node")?.focus();
        return false;
      }
      // Screen reader mode otherwise lets Tab also move browser focus.
      if (event.key === "Tab") event.preventDefault();
      // Screen reader mode also lets these move the hidden textarea's caret; IME text then lands
      // mid-textarea, but xterm reads it from the end, sending earlier keystrokes instead.
      if (event.type === "keydown" && CARET_KEYS.has(event.key)) event.preventDefault();
      return true;
    });
    let socket: WebSocket;
    let timer: ReturnType<typeof setTimeout>;
    let disposed = false;
    let exited = false;
    let frame = 0;
    const resize = () => {
      fit.fit();
      if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
    };
    const observer = new ResizeObserver(() => { cancelAnimationFrame(frame); frame = requestAnimationFrame(resize); });
    observer.observe(container.current);
    const sendInput = (bytes: Uint8Array) => {
      if (socket?.readyState !== WebSocket.OPEN || exited) return;
      for (let offset = 0; offset < bytes.length; offset += 64 * 1024) socket.send(bytes.subarray(offset, offset + 64 * 1024));
    };
    const input = term.onData((typed) => {
      const value = applyModifiers(typed, modsRef.current);
      if (value !== typed) setMods(NO_MODIFIERS);
      sendInput(new TextEncoder().encode(value));
    });
    sendRef.current = (value) => sendInput(new TextEncoder().encode(value));
    const binary = term.onBinary((value) => sendInput(Uint8Array.from(value, (ch) => ch.charCodeAt(0))));
    const connect = () => {
      setStatus(text.connecting);
      const url = new URL(`/api/v1/m/${encodeURIComponent(machine)}/sessions/${encodeURIComponent(sessionId)}/ws`, location.href);
      url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
      socket = new WebSocket(url);
      socket.binaryType = "arraybuffer";
      socket.onopen = () => {
        if (disposed) return;
        // Replay replaces the previous screen, rather than duplicating it on reconnect.
        term.reset();
        setStatus("");
        resize();
      };
      socket.onmessage = (event) => {
        if (disposed) return;
        if (event.data instanceof ArrayBuffer) term.write(new Uint8Array(event.data));
        else {
          try {
            const control = JSON.parse(event.data);
            if (control.type === "exit" && Number.isInteger(control.code)) {
              exited = true;
              setStatus(text.terminalExited.replace("{code}", String(control.code)));
            }
          } catch { /* Ignore unknown control messages. */ }
        }
      };
      socket.onclose = () => {
        if (disposed || exited) return;
        setStatus(text.reconnecting);
        timer = setTimeout(connect, 1000);
      };
    };
    connect();
    return () => {
      disposed = true;
      clearTimeout(timer);
      observer.disconnect();
      cancelAnimationFrame(frame);
      input.dispose();
      binary.dispose();
      socket.onclose = null;
      socket.close();
      termRef.current = null;
      sendRef.current = () => {};
      term.dispose();
    };
  }, [machine, sessionId, generation, data.offline]);

  return <div className="terminal-face nodrag nowheel" onKeyDown={(e) => e.stopPropagation()} onKeyUp={(e) => e.stopPropagation()}>
    <div className="terminal-screen">
      <div className="terminal-host" ref={container} style={{ width: `calc(${zoom * 100}% + ${SCROLLBAR_WIDTH}px)`, height: `${zoom * 100}%`, transform: `scale(${1 / zoom})` }} />
    </div>
    <div className="terminal-keys" role="toolbar" aria-label={text.terminalKeys}>
      {ACCESSORY_KEYS.map((key) => (
        <button
          key={key}
          type="button"
          aria-label={key === "CtrlC" ? "Ctrl+C" : key}
          // Keep the focus, and so the soft keyboard, on the terminal.
          onPointerDown={(e) => e.preventDefault()}
          onClick={() => { sendRef.current(keySequence(key, termRef.current?.modes.applicationCursorKeysMode ?? false)); setMods(NO_MODIFIERS); }}
        >
          {KEY_LABELS[key]}
        </button>
      ))}
      {(["ctrl", "alt"] as const).map((mod) => (
        <button
          key={mod}
          type="button"
          aria-pressed={mods[mod]}
          onPointerDown={(e) => e.preventDefault()}
          onClick={() => { setMods((m) => ({ ...m, [mod]: !m[mod] })); termRef.current?.focus(); }}
        >
          {mod === "ctrl" ? "Ctrl" : "Alt"}
        </button>
      ))}
    </div>
    <p className="notice" role="status">{status}</p>
  </div>;
}
