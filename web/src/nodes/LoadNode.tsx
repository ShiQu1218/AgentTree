import { Handle, Position, type NodeProps } from "@xyflow/react";
import { formatBytes, type FlowNode } from "../graph";
import { text } from "../i18n";
import { Title } from "./Title";

interface MeterProps {
  id: string;
  label: string;
  /** Text to show, or null when the reading is missing. */
  value: string | null;
  /** 0 to 1, or null for no bar. */
  fraction: number | null;
}

function Meter({ id, label, value, fraction }: MeterProps) {
  return (
    <div className="meter" data-testid={`metric-${id}`}>
      <span className="meter-label">{label}</span>
      <span className={value === null ? "meter-value missing" : "meter-value mono"}>{value ?? text.notAvailable}</span>
      <span className="meter-track" aria-hidden="true">
        <span className="meter-fill" style={{ width: `${Math.min(Math.max(fraction ?? 0, 0), 1) * 100}%` }} />
      </span>
    </div>
  );
}

function percent(value: number | null | undefined): Pick<MeterProps, "value" | "fraction"> {
  return value == null ? { value: null, fraction: null } : { value: `${Math.round(value)}%`, fraction: value / 100 };
}

function usage(used: number | null | undefined, total: number | null | undefined): Pick<MeterProps, "value" | "fraction"> {
  if (used == null || total == null || total <= 0) return { value: null, fraction: null };
  return { value: `${formatBytes(used)} / ${formatBytes(total)}`, fraction: used / total };
}

export function LoadNode({ data }: NodeProps<FlowNode>) {
  const { machine, node, offline, metrics } = data;
  return (
    <div className="node load" data-testid="node-load">
      <Handle type="target" position={Position.Left} id="host" />
      <header>
        <Title machine={machine.id} node={node.id} title={node.title} locked={offline} />
      </header>
      <Meter id="cpu" label={text.cpu} {...percent(metrics?.cpuPercent)} />
      <Meter id="memory" label={text.memory} {...usage(metrics?.memoryUsedBytes, metrics?.memoryTotalBytes)} />
      <Meter id="gpu" label={text.gpu} {...percent(metrics?.gpu?.usagePercent)} />
      <Meter id="vram" label={text.vram} {...usage(metrics?.gpu?.vramUsedBytes, metrics?.gpu?.vramTotalBytes)} />
    </div>
  );
}
