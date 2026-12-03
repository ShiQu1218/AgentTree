import { useEffect, useState } from "react";
import { text } from "./i18n";
import { QrCode } from "./nodes/QrCode";
import { useViewer } from "./viewer";

const COPIED_MS = 2000;

/** The address a phone signed in to the same Tailscale user opens, with a QR code to scan it. */
export function MobileAccess() {
  const { mobileUrl } = useViewer();
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), COPIED_MS);
    return () => clearTimeout(timer);
  }, [copied]);
  if (!mobileUrl) return null;
  const copy = async () => {
    try {
      await navigator.clipboard?.writeText(mobileUrl);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  return (
    <section className="sheet-section" aria-labelledby="connection-mobile-title" data-testid="mobile-access">
      <h3 id="connection-mobile-title">{text.mobileTitle}</h3>
      <div className="form-field">
        <label htmlFor="connection-mobile-url">{text.mobileUrl}</label>
        <div className="joined">
          <input id="connection-mobile-url" type="text" readOnly value={mobileUrl} className="mono" aria-describedby="connection-mobile-help" />
          <button type="button" onClick={() => void copy()}>{copied ? text.copied : text.copy}</button>
        </div>
        <p id="connection-mobile-help" className="field-note">{text.mobileHelp}</p>
      </div>
      <QrCode value={mobileUrl} label={text.mobileQrLabel} />
    </section>
  );
}
