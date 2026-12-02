import type { State } from "./graph";

/** The product's name and mark, with the computer this canvas is served from. */
export function Brand({ state }: { state: State }) {
  const self = Object.values(state.machines).find((m) => m.self);
  return (
    <h1 className="brand">
      <svg viewBox="0 0 20 20" aria-hidden="true">
        <path d="M5 10h3.5c1.5 0 2-1 2.75-2.5S12.5 5 14 5M8.5 10c1.5 0 2 1 2.75 2.5S12.5 15 14 15" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
        <circle cx="4.5" cy="10" r="2.5" fill="var(--hue)" />
        <circle cx="15.5" cy="5" r="2.25" fill="currentColor" />
        <circle cx="15.5" cy="15" r="2.25" fill="currentColor" />
      </svg>
      AgentTree
      {self && <span className="brand-sub">{self.name}</span>}
    </h1>
  );
}
