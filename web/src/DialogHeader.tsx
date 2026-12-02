import { text } from "./i18n";

/** The one header every dialog and settings sheet uses: title, one line on what it is for, and a close button. */
export function DialogHeader({ id, title, description, disabled, onClose }: { id: string; title: string; description?: string; disabled?: boolean; onClose: () => void }) {
  return (
    <header className="dialog-head">
      <div>
        <h2 id={id}>{title}</h2>
        {description && <p>{description}</p>}
      </div>
      <button type="button" className="dialog-close" aria-label={text.close} title={text.close} disabled={disabled} onClick={onClose}>
        <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" /></svg>
      </button>
    </header>
  );
}
