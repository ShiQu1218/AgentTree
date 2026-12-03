import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react()],
  // The Go binary embeds this folder.
  build: { outDir: "../internal/web/dist", emptyOutDir: true },
  test: {
    include: ["src/**/*.test.ts"],
    coverage: { provider: "v8", include: ["src/**/*.{ts,tsx}"], exclude: ["src/**/*.test.ts"], reporter: ["text-summary", "html"] },
  },
});
