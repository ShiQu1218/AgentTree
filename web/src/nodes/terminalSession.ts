export type SessionOffer = { machine: string; sessionId: string; generation?: number; running?: boolean };

/** Parses an agent's session offer; generation changes when a restart reuses the session ID. */
export function sessionOffer(value: unknown): SessionOffer | undefined {
  if (!value || typeof value !== "object") return;
  const offer = value as Record<string, unknown>;
  if (typeof offer.machine === "string" && offer.machine.length > 0 && offer.machine.length <= 128 &&
      typeof offer.sessionId === "string" && /^[a-z0-9]{1,64}$/.test(offer.sessionId)) {
    const parsed: SessionOffer = { machine: offer.machine, sessionId: offer.sessionId };
    if (Number.isSafeInteger(offer.generation) && (offer.generation as number) >= 0) parsed.generation = offer.generation as number;
    if (typeof offer.running === "boolean") parsed.running = offer.running;
    return parsed;
  }
}

/** Reports whether an agent has no running session, so opening its terminal should start it. */
export function agentStopped(sessionValue: unknown, status?: { state: string; message?: string }): boolean {
  return !sessionValue || status?.message === "Not started" || Boolean(status?.message?.startsWith("Exited")) ||
    status?.state === "error" || sessionOffer(sessionValue)?.running === false;
}
