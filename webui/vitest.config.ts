import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  define: {
    __APP_VERSION__: JSON.stringify("test"),
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: [
      "tests/core/**/*.spec.ts",
      "tests/i18n/**/*.spec.ts",
      "tests/openui/**/*.spec.ts",
      "tests/openui/**/*.spec.tsx",
      "tests/state/**/*.spec.ts",
      "tests/component/**/*.spec.tsx",
      "tests/contract/**/*.spec.ts",
    ],
    setupFiles: ["tests/setup.react.ts"],
    restoreMocks: true,
  },
});
