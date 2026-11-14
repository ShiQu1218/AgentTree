import { useCallback, useContext, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ApiError, callNode, type FieldDef } from "../api";
import { statusOffer, type NodeData } from "../graph";
import { fieldHelp, fieldLabel, text } from "../i18n";
import { Path } from "./Path";
import { Box } from "./Box";
import { ActionsContext } from "./Title";

export interface WidgetProps {
  data: NodeData;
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
  return <input type="checkbox" className="nodrag" aria-label={fieldLabel(field)} checked={value === true} disabled={disabled} onChange={(e) => commit(e.target.checked)} onKeyDown={keep} />;
}

function Select(props: WidgetProps) {
  const { data, field, value, disabled, commit } = props;
  const action = (field.options as { call?: unknown } | null)?.call;
  const [remote, setRemote] = useState<unknown>([]);
  const [state, setState] = useState("");
  const [failure, setFailure] = useState("");
  // When the list cannot be read, the person may type the value instead.
  const [manual, setManual] = useState(false);
  const busy = useRef(false);
  const initiallySet = useRef(value != null && value !== "");
  const load = useCallback(async () => {
    if (typeof action !== "string" || disabled || busy.current) return;
    busy.current = true;
    setState(text.loading);
    try {
      const result = await callNode<unknown>(data.machine.id, data.node.id, action);
      if (!Array.isArray(result) || result.some((o) => typeof o !== "string" && !(o && typeof o.value === "string" && typeof o.label === "string"))) throw new Error();
      setRemote(result);
      setState("");
      setFailure("");
    } catch (reason) {
      setState(text.optionsFailed);
      setFailure(reason instanceof ApiError && reason.message ? reason.message : text.optionsFailed);
    } finally {
      busy.current = false;
    }
  }, [action, disabled, data.machine.id, data.node.id]);
  useEffect(() => { if (initiallySet.current) void load(); }, [load]);
  if (!Array.isArray(field.options) && typeof action !== "string") return <Box {...props} />;
  const list = Array.isArray(field.options) ? field.options : remote;
  const options: { value: string; label: string }[] = Array.isArray(list) ? list.flatMap((o) => typeof o === "string" ? [{ value: o, label: o }] : o && typeof o.value === "string" && typeof o.label === "string" ? [o] : []) : [];
  const current = typeof value === "string" ? value : "";
  if (current && !options.some((o) => o.value === current)) options.unshift({ value: current, label: current });
  const fallback = typeof action === "string" && (manual || failure) && (
    <>
      {failure && !manual && <p className="field-error" role="alert">{failure}</p>}
      <button type="button" className="nodrag link-button" disabled={disabled} onKeyDown={keep} onClick={() => setManual(!manual)}>
        {manual ? text.chooseFromList : text.typeInstead}
      </button>
    </>
  );
  if (manual) return <><Box {...props} />{fallback}</>;
  return (
    <>
    <select className="nodrag" aria-label={fieldLabel(field)} value={current} disabled={disabled} onPointerDown={() => void load()} onChange={(e) => commit(e.target.value === "" ? null : e.target.value)} onKeyDown={(e) => {
      if (["Enter", " ", "ArrowDown", "ArrowUp", "F4"].includes(e.key)) void load();
      keep(e);
    }}>
      <option value="" />
      {state && <option disabled>{state}</option>}
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
    {fallback}
    </>
  );
}

export function Rows({ value }: { value: unknown }) {
  const rows = (value as { rows?: unknown } | null)?.rows;
  if (!Array.isArray(rows)) return <span>{text.notAvailable}</span>;
  return (
    <dl className="display-rows">
      {rows.map((row, index) => row && typeof row.label === "string" && ["string", "number", "boolean"].includes(typeof row.value) ? (
        <div key={index}><dt>{row.label}</dt><dd>{String(row.value)}</dd></div>
      ) : null)}
    </dl>
  );
}

function Gauge({ field, value }: WidgetProps) {
  const reading = typeof value === "number" ? value : (value as Record<string, unknown> | null)?.[field.name] ?? (value as { value?: unknown } | null)?.value;
  const fraction = typeof reading === "number" && Number.isFinite(reading) ? Math.min(1, Math.max(0, reading)) : null;
  return <div className="meter" role="meter" aria-label={field.label ?? field.name} aria-valuemin={0} aria-valuemax={1} aria-valuenow={fraction ?? undefined} aria-valuetext={fraction === null ? text.notAvailable : undefined}>
    <span className="meter-value mono">{fraction === null ? text.notAvailable : `${Math.round(fraction * 100)}%`}</span>
    <span className="meter-track" aria-hidden="true"><span className="meter-fill" style={{ width: `${(fraction ?? 0) * 100}%` }} /></span>
  </div>;
}

/**
 * Widgets by name. An unknown widget is drawn as a text box. To add one:
 * write a component taking WidgetProps, then list it here.
 */
const widgets: Record<string, (props: WidgetProps) => React.ReactNode> = {
  toggle: Toggle,
  select: Select,
  path: Path,
  rows: Rows,
  gauge: Gauge,
};

/** The form built from a node type's fields. */
export function Fields({ data }: { data: NodeData }) {
  const { setField } = useContext(ActionsContext);
  const fields = data.type?.fields ?? [];
  if (fields.length === 0) return null;
  const enabledField = fields.find((f) => f.name === "enabled" && f.widget === "toggle");
  const modelField = fields.find((f) => f.name === "model");
  const enabledValue = enabledField ? (data.node.fields.enabled ?? enabledField.default) === true : true;
  const modelValue = modelField ? data.node.fields.model ?? modelField.default : undefined;
  const showEnableHint = Boolean(enabledField && modelField && !enabledValue && typeof modelValue === "string" && modelValue !== "" && modelValue !== "default");
  return (
    <div className="fields">
      {fields.map((field) => {
        const display = field.widget === "rows" || field.widget === "gauge";
        const Widget = field.secret && !display ? Box : widgets[field.widget] ?? Box;
        return (
          <div className="field" key={field.name}>
            <span>{fieldLabel(field)}</span>
            <Widget
              data={data}
              field={field}
              value={display ? statusOffer(data) : field.secret ? "" : data.node.fields[field.name] ?? field.default}
              secretSet={data.node.secretSet?.includes(field.name)}
              disabled={data.offline}
              commit={(value) => setField(data.machine.id, data.node.id, field.name, value)}
            />
            {field.help && (
              <details className="field-help nodrag" onKeyDown={keep}>
                <summary>{text.howToSet}</summary>
                <p>{fieldHelp(field)}</p>
              </details>
            )}
            {field.secret && data.node.secretSet?.includes(field.name) && field.widget !== "number" && field.widget !== "toggle" && (
              <button type="button" className="nodrag" disabled={data.offline} onKeyDown={keep} onClick={() => setField(data.machine.id, data.node.id, field.name, "")}>{text.secretClear}</button>
            )}
          </div>
        );
      })}
      {showEnableHint && (
        <button
          type="button"
          className="nodrag quick-action"
          disabled={data.offline}
          onKeyDown={keep}
          onClick={() => setField(data.machine.id, data.node.id, "enabled", true)}
        >
          {text.enableEngine}
        </button>
      )}
    </div>
  );
}
