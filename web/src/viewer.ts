import { useSyncExternalStore } from "react";

/** Who is looking at this canvas, as the daemon that served it reports. */
export interface Viewer {
  /** This computer's own canvas, opened through `agenttree open`. Only it may change host-local settings. */
  loopback: boolean;
  /** Where a phone of the same Tailscale user opens this canvas; shown on the loopback canvas only. */
  mobileUrl?: string;
}

// Until the daemon answers, nothing is hidden: the daemon refuses remote changes either way.
let current: Viewer = { loopback: true };
const listeners = new Set<() => void>();

/** Reads the viewer from /api/v1/local/info; anything unexpected keeps the loopback default. */
export function viewerFrom(info: unknown): Viewer {
  const raw = (typeof info === "object" && info !== null ? info : {}) as { loopback?: unknown; mobileUrl?: unknown };
  const loopback = raw.loopback !== false;
  const mobileUrl = loopback && typeof raw.mobileUrl === "string" && /^https?:\/\//.test(raw.mobileUrl) ? raw.mobileUrl : undefined;
  return mobileUrl ? { loopback, mobileUrl } : { loopback };
}

export function setViewer(info: unknown): void {
  current = viewerFrom(info);
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useViewer(): Viewer {
  return useSyncExternalStore(subscribe, () => current);
}

/** Whether host-local settings of machine may be changed here: on that computer's own loopback canvas only. */
export function hostControls(machine: { self: boolean }, viewer: Viewer): boolean {
  return machine.self && viewer.loopback;
}
