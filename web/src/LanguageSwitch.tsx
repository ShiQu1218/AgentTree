import { language, text } from "./i18n";
import { switchLanguage } from "./language";

/** Switches between English and Traditional Chinese; each is named in its own language. */
export function LanguageSwitch() {
  const next = language === "en" ? "zh-Hant" : "en";
  return (
    <button type="button" className="plugins-button" lang={next} title={text.switchLanguage} onClick={() => switchLanguage(next)}>
      {next === "en" ? "English" : "中文"}
    </button>
  );
}
