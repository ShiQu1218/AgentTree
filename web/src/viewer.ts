import { useSyncExternalStore } from "react";

/** Who is looking at this canvas, as the daemon that served it reports. */
export interface Viewer {
  /** This computer's own canvas, opened through `agenttree open`. Only it may change host-local settings. */
  loopback: boolean;
  /** Where a phone of the same Tailscale user opens this canvas; shown on the loopback canvas only. */
  mobileUrl?: string;
}

// Until the daemon answers, and if it never does, host controls stay hidden: a remote viewer must
// not be offered settings the daemon will refuse, and the loopback canvas shows them once it answers.
let current: Viewer = { loopback: false };
const listeners = new Set<() => void>();

/** Reads the viewer from /api/v1/local/info; only an explicit loopback: true is this computer's own canvas. */
export function viewerFrom(info: unknown): Viewer {
  const raw = (typeof info === "object" && info !== null ? info : {}) as { loopback?: unknown; mobileUrl?: unknown };
  const loopback = raw.loopback === true;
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

export function getViewer(): Viewer {
  return current;
}

export function useViewer(): Viewer {
  return useSyncExternalStore(subscribe, getViewer);
}

/** Whether host-local settings of machine may be changed here: on that computer's own loopback canvas only. */
export function hostControls(machine: { self: boolean }, viewer: Viewer): boolean {
  return machine.self && viewer.loopback;
}
