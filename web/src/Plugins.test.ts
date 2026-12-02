import { describe, expect, test } from "vitest";
import { shortSource } from "./Plugins";

describe("shortSource", () => {
  test("drops the scheme, the .git suffix and a trailing slash", () => {
    expect(shortSource("https://github.com/ShiQu1218/agenttree-claude-code.git")).toBe("github.com/ShiQu1218/agenttree-claude-code");
    expect(shortSource("https://example.com/team/repo/")).toBe("example.com/team/repo");
  });

  test("leaves an address without a scheme as it is", () => {
    expect(shortSource("git@github.com:team/repo")).toBe("git@github.com:team/repo");
  });
});
