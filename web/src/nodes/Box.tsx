import { useEffect, useState } from "react";
import { fieldLabel, text } from "../i18n";
import type { WidgetProps } from "./Fields";

/** A text or number box that stores its value on Enter or when focus leaves. */
export function Box({ field, value, disabled, commit, secretSet }: WidgetProps) {
  const numeric = field.widget === "number";
  // Secret values never reach the canvas; secretSet only says one is saved.
  const shown = field.secret || value == null ? "" : String(value);
  const [draft, setDraft] = useState(shown);
  useEffect(() => setDraft(shown), [shown]);
  const save = () => {
    if (draft === shown) return;
    if (draft === "") commit(null);
    else if (field.widget === "toggle") {
      if (draft !== "true" && draft !== "false") { setDraft(shown); return; }
      commit(draft === "true");
    }
    else if (!numeric) commit(draft);
    else if (Number.isFinite(Number(draft))) commit(Number(draft));
    else { setDraft(shown); return; }
    if (field.secret) setDraft("");
  };
  return (
    <input
      className="nodrag"
      type={field.secret ? "password" : numeric ? "number" : "text"}
      aria-label={fieldLabel(field)}
      placeholder={secretSet ? text.secretSaved : undefined}
      value={draft}
      disabled={disabled}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={save}
      onKeyDown={(e) => {
        if (e.key === "Enter") e.currentTarget.blur();
        if (e.key === "Escape") setDraft(shown);
        e.stopPropagation();
      }}
    />
  );
}

