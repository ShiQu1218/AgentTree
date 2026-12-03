/**
 * Keeps the canvas inside the part of the screen a soft keyboard leaves visible.
 * Android Chrome resizes the layout itself (interactive-widget=resizes-content in index.html);
 * iOS Safari only shrinks the visual viewport, so the page reads it here.
 */

/** How many pixels of the layout viewport's bottom the keyboard covers. */
export function keyboardInset(layoutHeight: number, visualHeight: number, visualOffsetTop: number): number {
  return Math.max(0, Math.round(layoutHeight - visualHeight - visualOffsetTop));
}

export function trackVisualViewport(win: Window = window): () => void {
  const viewport = win.visualViewport;
  if (!viewport) return () => {};
  const root = win.document.documentElement;
  const update = () => {
    root.style.setProperty("--app-height", `${Math.round(viewport.height)}px`);
    root.style.setProperty("--keyboard-inset", `${keyboardInset(win.innerHeight, viewport.height, viewport.offsetTop)}px`);
  };
  update();
  viewport.addEventListener("resize", update);
  viewport.addEventListener("scroll", update);
  return () => {
    viewport.removeEventListener("resize", update);
    viewport.removeEventListener("scroll", update);
  };
}
