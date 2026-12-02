import * as QRCode from "qrcode";
import { text } from "../i18n";

const QUIET_ZONE = 4;

/** The dark modules of a QR code as rows of booleans. Throws when the value is too long. */
export function qrSvgMatrix(value: string): boolean[][] {
  const { modules } = QRCode.create(value, { errorCorrectionLevel: "M" });
  return Array.from({ length: modules.size }, (_, row) => Array.from({ length: modules.size }, (_, col) => modules.get(row, col) === 1));
}

/** A QR code drawn as plain SVG, so the page needs no inline script or style. */
export function QrCode({ value, label }: { value: string; label: string }) {
  let matrix: boolean[][];
  try {
    matrix = qrSvgMatrix(value);
  } catch {
    return <p className="notice" role="alert">{text.llmQrFailed}</p>;
  }
  const size = matrix.length + QUIET_ZONE * 2;
  const path = matrix.flatMap((row, y) => row.map((dark, x) => (dark ? `M${x + QUIET_ZONE} ${y + QUIET_ZONE}h1v1h-1z` : ""))).join("");
  return (
    <svg className="qr-code" viewBox={`0 0 ${size} ${size}`} role="img" aria-label={label} shapeRendering="crispEdges">
      {/* Scanners need dark-on-light whatever the page theme is. */}
      <rect width={size} height={size} fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  );
}
