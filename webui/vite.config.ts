/// <reference types="vitest" />
import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [vue()],
  base: "/",
  define: {
    __APP_VERSION__: JSON.stringify("1.0.0"),
  },
  server: {
    port: 5173,
    proxy: {
      // Dev against a local ACP Prod runtime (same-origin simulation).
      "/v1": {
        target: process.env.ACP_PROD_DEV_URL || "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "dist",
    sourcemap: true,
  },
});
