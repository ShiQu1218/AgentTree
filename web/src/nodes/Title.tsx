import { createContext, useContext, useEffect, useState } from "react";
import type { Position, Ref } from "../api";
import { text } from "../i18n";

/** What a node may ask the canvas to do. */
export interface Actions {
  rename: (machine: string, node: string, title: string) => void;
  /** Stores one field; null returns it to its default. */
  setField: (machine: string, node: string, name: string, value: unknown) => void;
  addFromOutput: (from: Ref, screen: Position) => void;
  canQuickSetupAgent?: (machine: string) => boolean;
  quickSetupAgent?: (machine: string) => void;
  openAgentTerminal?: (machine: string, agentNode: string) => void;
}

export const ActionsContext = createContext<Actions>({ rename: () => {}, setField: () => {}, addFromOutput: () => {} });

interface TitleProps {
  machine: string;
  node: string;
  title: string;
  locked: boolean;
  selected: boolean;
}

/** A node title that turns into a text box on double-click. */
export function Title({ machine, node, title, locked, selected }: TitleProps) {
  const { rename } = useContext(ActionsContext);
  const [draft, setDraft] = useState<string | null>(null);
  useEffect(() => {
    if (!selected || locked) return;
    const renameKey = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented || event.key !== "F2" || document.querySelector("dialog[open]") || (event.target instanceof Element && event.target.closest("input, select, textarea, button, [contenteditable=true]"))) return;
      event.preventDefault();
      setDraft(title);
    };
    document.addEventListener("keydown", renameKey);
    return () => document.removeEventListener("keydown", renameKey);
  }, [selected, locked, title]);

  if (draft === null) {
    return (
      <span className="title" onDoubleClick={() => !locked && setDraft(title)}>
        {title}
      </span>
    );
  }
  const commit = () => {
    const next = draft.trim();
    if (next !== "" && next !== title) rename(machine, node, next);
    setDraft(null);
  };
  return (
    <input
      className="title-input nodrag"
      aria-label={text.name}
      autoFocus
      maxLength={80}
      value={draft}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") commit();
        if (e.key === "Escape") setDraft(null);
        e.stopPropagation(); // keep Delete and Backspace from removing the node
      }}
    />
  );
}
