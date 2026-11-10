import { createContext, useContext, useState } from "react";
import { text } from "../i18n";

/** What a node may ask the canvas to do. */
export interface Actions {
  rename: (machine: string, node: string, title: string) => void;
  /** Stores one field; null returns it to its default. */
  setField: (machine: string, node: string, name: string, value: unknown) => void;
}

export const ActionsContext = createContext<Actions>({ rename: () => {}, setField: () => {} });

interface TitleProps {
  machine: string;
  node: string;
  title: string;
  locked: boolean;
}

/** A node title that turns into a text box on double-click. */
export function Title({ machine, node, title, locked }: TitleProps) {
  const { rename } = useContext(ActionsContext);
  const [draft, setDraft] = useState<string | null>(null);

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
