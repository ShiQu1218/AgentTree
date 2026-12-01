import { describe, expect, test } from "vitest";
import { pickLanguage } from "./language";

describe("pickLanguage", () => {
  test("follows the browser when nothing is saved", () => {
    expect(pickLanguage(null, "zh-TW")).toBe("zh-Hant");
    expect(pickLanguage(null, "zh")).toBe("zh-Hant");
    expect(pickLanguage(null, "en-US")).toBe("en");
    expect(pickLanguage(null, "ja")).toBe("en");
  });

  test("a saved choice wins over the browser", () => {
    expect(pickLanguage("en", "zh-TW")).toBe("en");
    expect(pickLanguage("zh-Hant", "en-US")).toBe("zh-Hant");
  });

  test("ignores a saved value it does not know", () => {
    expect(pickLanguage("fr", "zh-TW")).toBe("zh-Hant");
    expect(pickLanguage("", "en")).toBe("en");
  });
});
