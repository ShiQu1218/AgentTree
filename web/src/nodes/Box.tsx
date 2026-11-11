import { useEffect, useState } from "react";
import type { WidgetProps } from "./Fields";

/** A text or number box that stores its value on Enter or when focus leaves. */
export function Box({ field, value, disabled, commit }: WidgetProps) {
  const numeric = field.widget === "number";
  const shown = field.secret && value ? "••••••••" : value == null ? "" : String(value);
  const [draft, setDraft] = useState(shown);
  useEffect(() => setDraft(shown), [shown]);
  const save = () => {
    if (draft === shown) return;
    if (draft === "") commit(null);
    else if (!numeric) commit(draft);
    else if (Number.isFinite(Number(draft))) commit(Number(draft));
    else setDraft(shown);
    if (field.secret) setDraft(draft ? "••••••••" : "");
  };
  return (
    <input
      className="nodrag"
      type={field.secret ? "password" : numeric ? "number" : "text"}
      aria-label={field.label ?? field.name}
      value={draft}
      disabled={disabled}
      onChange={(e) => setDraft(e.target.value)}
      onFocus={(e) => { if (field.secret) e.currentTarget.select(); }}
      onBlur={save}
      onKeyDown={(e) => {
        if (e.key === "Enter") e.currentTarget.blur();
        if (e.key === "Escape") setDraft(shown);
        e.stopPropagation();
      }}
    />
  );
}

