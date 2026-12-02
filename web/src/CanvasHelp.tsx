import { useState } from "react";
import { text } from "./i18n";

/**
 * How to use the canvas, behind a help button beside the zoom controls.
 * While the canvas holds only computers it opens by itself, as onboarding;
 * once the person opens or closes it, their choice wins.
 */
export function CanvasHelp({ onboarding }: { onboarding: boolean }) {
  const [chosen, setChosen] = useState<boolean | null>(null);
  const open = chosen ?? onboarding;
  return (
    <div className="canvas-help">
      {open && <p className="canvas-hint" id="canvas-hint" role="note">{text.canvasHint}</p>}
      <button type="button" className="canvas-help-button" aria-label={text.canvasHelp} title={text.canvasHelp} aria-expanded={open} aria-controls="canvas-hint" onClick={() => setChosen(!open)}>
        ?
      </button>
    </div>
  );
}
