import { useContext, useEffect, useState, type KeyboardEvent } from "react";
import type { FieldDef } from "../api";
import type { NodeData } from "../graph";
import { text } from "../i18n";
import { ActionsContext } from "./Title";

interface WidgetProps {
  field: FieldDef;
  value: unknown;
  disabled: boolean;
  secretSet?: boolean;
  /** Stores a new value; null returns the field to its default. */
  commit: (value: unknown) => void;
}

/** Keeps typing in a field from deleting or moving the node. */
function keep(e: KeyboardEvent) {
  e.stopPropagation();
}

function Toggle({ field, value, disabled, commit }: WidgetProps) {
  return <input type="checkbox" className="nodrag" aria-label={field.label ?? field.name} checked={value === true} disabled={disabled} onChange={(e) => commit(e.target.checked)} />;
}

/** A text or number box that stores its value on Enter or when focus leaves. */
function Box({ field, value, disabled, commit, secretSet }: WidgetProps) {
  const numeric = field.widget === "number";
  const shown = value == null ? "" : String(value);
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
      aria-label={field.label ?? field.name}
      placeholder={secretSet ? text.secretSaved : undefined}
      value={draft}
      disabled={disabled}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={save}
      onKeyDown={(e) => {
        if (e.key === "Enter") save();
        if (e.key === "Escape") setDraft(shown);
        keep(e);
      }}
    />
  );
}

function Select({ field, value, disabled, commit }: WidgetProps) {
  const options = Array.isArray(field.options) ? field.options.filter((o): o is string => typeof o === "string") : null;
  // shortcut: options that come from the node ({call: ...}) fall back to a text box, until the select asks the node for them.
  if (options === null) return <Box field={field} value={value} disabled={disabled} commit={commit} />;
  const current = typeof value === "string" ? value : "";
  return (
    <select className="nodrag" aria-label={field.label ?? field.name} value={current} disabled={disabled} onChange={(e) => commit(e.target.value === "" ? null : e.target.value)} onKeyDown={keep}>
      <option value="" />
      {(options.includes(current) || current === "" ? options : [current, ...options]).map((o) => (
        <option key={o} value={o}>
          {o}
        </option>
      ))}
    </select>
  );
}

/**
 * Widgets by name. An unknown widget is drawn as a text box. To add one:
 * write a component taking WidgetProps, then list it here.
 */
const widgets: Record<string, (props: WidgetProps) => React.ReactNode> = {
  toggle: Toggle,
  select: Select,
};

/** The form built from a node type's fields. */
export function Fields({ data }: { data: NodeData }) {
  const { setField } = useContext(ActionsContext);
  const fields = data.type?.fields ?? [];
  if (fields.length === 0) return null;
  return (
    <div className="fields">
      {fields.map((field) => {
        const Widget = field.secret ? Box : widgets[field.widget] ?? Box;
        return (
          <label className="field" key={field.name}>
            <span>{field.label ?? field.name}</span>
            <Widget
              field={field}
              value={field.secret ? "" : data.node.fields[field.name] ?? field.default}
              secretSet={data.node.secretSet?.includes(field.name)}
              disabled={data.offline}
              commit={(value) => setField(data.machine.id, data.node.id, field.name, value)}
            />
            {field.secret && data.node.secretSet?.includes(field.name) && field.widget !== "number" && field.widget !== "toggle" && (
              <button type="button" className="nodrag" disabled={data.offline} onKeyDown={keep} onClick={() => setField(data.machine.id, data.node.id, field.name, "")}>{text.secretClear}</button>
            )}
          </label>
        );
      })}
    </div>
  );
}
