export type Language = "en" | "zh-Hant";

const STORAGE_KEY = "agenttree.language";

/** A language the person chose wins over the browser's. */
export function pickLanguage(saved: string | null, browser: string): Language {
  if (saved === "en" || saved === "zh-Hant") return saved;
  return browser.toLowerCase().startsWith("zh") ? "zh-Hant" : "en";
}

export function savedLanguage(): string | null {
  try { return localStorage.getItem(STORAGE_KEY); } catch { return null; }
}

/** Stores the choice and reloads, since the interface text is picked once at start. */
export function switchLanguage(next: Language): void {
  try { localStorage.setItem(STORAGE_KEY, next); } catch { /* the reload then keeps the browser's language */ }
  location.reload();
}
