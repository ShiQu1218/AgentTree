import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";

const machines = [
  { id: "nA", name: "alpha", dnsName: "nA.example.ts.net", os: "linux", state: "online", self: true, version: "test", protocol: 1 },
  { id: "nB", name: "beta", dnsName: "nB.example.ts.net", os: "windows", state: "offline", self: false, version: "test", protocol: 1 },
];
const computer = (y: number) => ({ id: "computer", type: "computer", title: "Computer", fields: {}, inputs: {}, position: { x: 0, y } });
const events = [
  { type: "machines", data: machines },
  { type: "snapshot", machine: "nA", data: { nodes: [computer(0), { id: "aaaa", type: "load", title: "Load", fields: {}, inputs: { host: [{ machine: "nA", node: "computer", port: "host" }] }, position: { x: 340, y: 0 } }] } },
  { type: "snapshot", machine: "nB", data: { nodes: [computer(260)] } },
];

/** Replaces the event stream with a fixed one, so the canvas renders without a daemon. */
async function open(page: Page): Promise<void> {
  // Dialogs fade in; axe would otherwise measure contrast against a half-transparent sheet.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript((initial) => {
    class FakeSource {
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      private listeners: Record<string, ((m: { data: string }) => void)[]> = {};
      constructor() {
        setTimeout(() => {
          this.onopen?.();
          for (const event of initial as { type: string }[]) for (const l of this.listeners[event.type] ?? []) l({ data: JSON.stringify(event) });
        }, 0);
      }
      addEventListener(type: string, listener: (m: { data: string }) => void) { (this.listeners[type] ??= []).push(listener); }
      close() {}
    }
    (window as unknown as Record<string, unknown>).EventSource = FakeSource;
  }, events);
  await page.route("**/api/v1/m/*/plugins", (route) => route.fulfill({ json: [] }));
  await page.goto("/");
  await expect(page.locator('[data-id="nA/computer"]')).toBeVisible();
}

/** WCAG 2.1 A and AA rules; any violation fails with the rule id and the offending elements. */
async function expectNoViolations(page: Page): Promise<void> {
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`)).toEqual([]);
}

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`${colorScheme} theme`, () => {
    test.use({ colorScheme });

    test("the canvas has no WCAG A/AA violations", async ({ page }) => {
      await open(page);
      await expectNoViolations(page);
    });

    test("the plugins dialog has no WCAG A/AA violations", async ({ page }) => {
      await open(page);
      await page.getByRole("button", { name: "Plugins", exact: true }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
      await expectNoViolations(page);
    });
  });
}
