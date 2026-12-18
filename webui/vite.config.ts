import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  base: "/",
  define: {
    __APP_VERSION__: JSON.stringify("1.0.0"),
  },
  server: {
    port: 5173,
    proxy: {
      "/v1": {
        target: process.env.ACP_PROD_DEV_URL || "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "dist",
    sourcemap: true,
    rollupOptions: {
      output: {
        manualChunks: {
          openui: ["@openuidev/react-lang", "@openuidev/react-ui"],
        },
      },
    },
  },
});
