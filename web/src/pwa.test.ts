import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const web = fileURLToPath(new URL("..", import.meta.url));
const manifest = JSON.parse(readFileSync(`${web}/public/manifest.webmanifest`, "utf8")) as {
  name: string;
  short_name: string;
  start_url: string;
  scope: string;
  display: string;
  theme_color: string;
  background_color: string;
  icons: { src: string; sizes: string; type: string; purpose?: string }[];
};
const html = readFileSync(`${web}/index.html`, "utf8");

describe("web app manifest", () => {
  it("opens the canvas full screen from the Home Screen", () => {
    expect(manifest.name).toBe("AgentTree");
    expect(manifest.short_name).toBe("AgentTree");
    expect(manifest.start_url).toBe("/");
    expect(manifest.scope).toBe("/");
    expect(manifest.display).toBe("standalone");
    expect(manifest.theme_color).toMatch(/^#[0-9a-f]{6}$/i);
    expect(manifest.background_color).toMatch(/^#[0-9a-f]{6}$/i);
  });

  it("lists 192 and 512 pixel PNG icons, one maskable, and every icon file exists", () => {
    const pngs = manifest.icons.filter((i) => i.type === "image/png");
    expect(pngs.map((i) => i.sizes)).toEqual(expect.arrayContaining(["192x192", "512x512"]));
    expect(manifest.icons.some((i) => i.purpose === "maskable")).toBe(true);
    for (const icon of manifest.icons) expect(existsSync(`${web}/public${icon.src}`), icon.src).toBe(true);
  });
});

describe("index.html", () => {
  it("links the manifest and the iOS Home Screen icon", () => {
    expect(html).toContain('<link rel="manifest" href="/manifest.webmanifest" />');
    expect(html).toContain('<link rel="apple-touch-icon" href="/apple-touch-icon.png" />');
    expect(existsSync(`${web}/public/apple-touch-icon.png`)).toBe(true);
  });

  it("runs full screen on iOS and Android", () => {
    expect(html).toContain('name="apple-mobile-web-app-capable" content="yes"');
    expect(html).toContain('name="mobile-web-app-capable" content="yes"');
    expect(html).toMatch(/name="theme-color"/);
  });

  it("reaches under a notch and resizes for the soft keyboard", () => {
    const viewport = /name="viewport" content="([^"]+)"/.exec(html)?.[1] ?? "";
    expect(viewport).toContain("width=device-width");
    expect(viewport).toContain("viewport-fit=cover");
    expect(viewport).toContain("interactive-widget=resizes-content");
    // Page zoom stays available for accessibility.
    expect(viewport).not.toContain("user-scalable=no");
  });
});
