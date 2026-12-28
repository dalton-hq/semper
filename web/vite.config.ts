/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The build goes into the Go embed folder (ARCHITECTURE 14).
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "../internal/web/dist/app",
    emptyOutDir: true,
    // One local bundle served from 127.0.0.1; about 180 KB gzipped.
    chunkSizeWarningLimit: 800,
  },
  server: {
    port: 5173,
    strictPort: true,
    // The logo comes from the repo's brand folder (DESIGN 8.1), outside web/.
    // The usage declarations for the in-page demo are the daemon's golden file (DECISIONS 183).
    fs: { allow: [".", "../assets/brand", "../testdata/golden/usage"] },
  },
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["src/test/setup.ts"],
    testTimeout: 20_000,
    // tokens.test.ts reads the color tokens as written; other CSS stays stubbed.
    css: { include: [/tokens\.css/] },
  },
});
