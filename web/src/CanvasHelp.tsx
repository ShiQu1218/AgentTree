import { ControlButton } from "@xyflow/react";
import { useState } from "react";
import { text } from "./i18n";

/**
 * How to use the canvas: the last button of the zoom controls, with the hint opening beside them.
 * While the canvas holds only computers it opens by itself, as onboarding;
 * once the person opens or closes it, their choice wins.
 */
export function CanvasHelp({ onboarding }: { onboarding: boolean }) {
  const [chosen, setChosen] = useState<boolean | null>(null);
  const open = chosen ?? onboarding;
  return (
    <>
      <ControlButton className="canvas-help-button" aria-label={text.canvasHelp} title={text.canvasHelp} aria-expanded={open} aria-controls="canvas-hint" onClick={() => setChosen(!open)}>
        ?
      </ControlButton>
      {open && <p className="canvas-hint" id="canvas-hint" role="note">{text.canvasHint}</p>}
    </>
  );
}
