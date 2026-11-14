import { defineConfig } from "@playwright/test";

// E2E_PORT lets parallel worktrees run e2e without reusing each other's dev server.
const port = Number(process.env.E2E_PORT) || 4173;

export default defineConfig({
  testDir: "tests/e2e",
  fullyParallel: true,
  reporter: "list",
  use: { baseURL: `http://127.0.0.1:${port}`, viewport: { width: 1280, height: 800 }, channel: process.env.E2E_BROWSER_CHANNEL },
  webServer: {
    command: `npm run dev -- --host 127.0.0.1 --port ${port} --strictPort`,
    url: `http://127.0.0.1:${port}`,
    reuseExistingServer: !process.env.CI,
  },
});
