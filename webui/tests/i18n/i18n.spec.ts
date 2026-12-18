import { describe, expect, it } from "vitest";
import { dictionaries, interpolate, t } from "../../src/i18n";

describe("i18n", () => {
  it("keeps both dictionaries in sync", () => {
    expect(Object.keys(dictionaries["zh-CN"]).sort()).toEqual(
      Object.keys(dictionaries["en-US"]).sort(),
    );
  });

  it("interpolates named params", () => {
    expect(interpolate("hello {name}", { name: "Ada" })).toBe("hello Ada");
  });

  it("falls back to zh-CN for a missing English key", () => {
    expect(t("common.refresh", {}, "en-US")).toBe("Refresh");
    expect(t("common.refresh", {}, "zh-CN")).toBe("刷新");
  });

  it("returns the key when both dictionaries miss it", () => {
    expect(t("missing.key", {}, "zh-CN")).toBe("missing.key");
  });
});
