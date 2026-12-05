import { defineConfig } from "vitest/config";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [vue()],
  test: {
    environment: "jsdom",
    globals: true,
    include: [
      "tests/unit/**/*.spec.ts",
      "tests/component/**/*.spec.ts",
      "tests/contract/**/*.spec.ts",
    ],
    setupFiles: ["tests/setup.ts"],
    restoreMocks: true,
  },
});
