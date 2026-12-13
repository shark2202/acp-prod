import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [react(), vue()],
  define: {
    __APP_VERSION__: JSON.stringify("test"),
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: [
      "tests/unit/**/*.spec.ts",
      "tests/component/**/*.spec.ts",
      "tests/core/**/*.spec.ts",
      "tests/i18n/**/*.spec.ts",
      "tests/openui/**/*.spec.ts",
      "tests/openui/**/*.spec.tsx",
      "tests/state/**/*.spec.ts",
      "tests/component/**/*.spec.tsx",
      "tests/contract/**/*.spec.ts",
    ],
    setupFiles: ["tests/setup.ts", "tests/setup.react.ts"],
    restoreMocks: true,
  },
});
