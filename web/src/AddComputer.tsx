import { useState } from "react";
import type { State } from "./graph";
import { DialogHeader } from "./DialogHeader";
import { text } from "./i18n";

const DISMISSED_KEY = "agenttree.addComputerDismissed";
const COPIED_MS = 2000;

/** The same one-line installs as the README. */
const INSTALLS = [
  { os: "Windows (PowerShell)", command: "irm https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.ps1 | iex" },
  { os: "Linux", command: "curl -fsSL https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.sh | sh" },
];

function readDismissed(): boolean {
  try { return localStorage.getItem(DISMISSED_KEY) === "1"; } catch { return false; }
}

/** Shown on a fresh canvas, this computer alone with no other nodes: how to add the next one. */
export function AddComputer({ state }: { state: State }) {
  const [dismissed, setDismissed] = useState(readDismissed);
  const [copied, setCopied] = useState("");
  const machines = Object.values(state.machines);
  const nodeCount = Object.values(state.nodes).reduce((sum, nodes) => sum + Object.keys(nodes).length, 0);
  // Once nodes are being added the person is busy building; the card would only cover them.
  if (dismissed || machines.length !== 1 || !machines[0].self || nodeCount > 1) return null;
  const copy = async (command: string) => {
    try {
      await navigator.clipboard.writeText(command);
      setCopied(command);
      setTimeout(() => setCopied((current) => (current === command ? "" : current)), COPIED_MS);
    } catch {
      // Without clipboard access the command is still there to select by hand.
    }
  };
  const dismiss = () => {
    setDismissed(true);
    try { localStorage.setItem(DISMISSED_KEY, "1"); } catch { /* shown again next time */ }
  };
  return (
    <section className="add-computer" aria-labelledby="add-computer-title">
      <DialogHeader id="add-computer-title" title={text.addComputerTitle} description={text.addComputerHelp} onClose={dismiss} />
      <div className="add-computer-body">
        {INSTALLS.map(({ os, command }) => (
          <div key={os} className="form-field">
            <span>{os}</span>
            <div className="joined">
              <code className="mono">{command}</code>
              <button type="button" onClick={() => void copy(command)}>{copied === command ? text.copied : text.copy}</button>
            </div>
          </div>
        ))}
      </div>
      <p className="add-computer-foot">{text.addComputerCloudflare}</p>
    </section>
  );
}
