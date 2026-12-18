import { describe, expect, it } from "vitest";
import {
  formatCountdown,
  relativeTime,
  statusLabel,
  usageCost,
  usageText,
  waitReasonLabel,
} from "../../src/core/format";

describe("format", () => {
  it("FR-UI-SESS3 maps session states and wait reasons", () => {
    expect(statusLabel("waiting")).toMatchObject({ label: "等待", tone: "warning" });
    expect(statusLabel("unknown_state").label).toBe("unknown_state");
    expect(waitReasonLabel("permission")).toBe("等待审批");
  });

  it("FR-UI-APP2 formats a countdown", () => {
    const now = Date.parse("2026-12-05T00:00:00Z");
    expect(formatCountdown("2026-12-05T00:03:12Z", now)).toBe("3:12");
    expect(formatCountdown("2026-12-04T23:59:00Z", now)).toBe("0:00");
  });

  it("FR-UI-TURN6 formats usage defensively", () => {
    expect(usageText({ input_tokens: 1200, output_tokens: 3400 })).toBe("1,200 / 3,400");
    expect(usageText(undefined)).toBe("—");
    expect(usageText({})).toBe("—");
    // Explicit provenance: unreported must not look like 0/0.
    expect(usageText({ input_tokens: 0, output_tokens: 0, tokens_reported: false })).toBe("未上报");
    expect(usageText({ input_tokens: 0, output_tokens: 0, tokens_reported: true })).toBe("0 / 0");
    expect(usageCost({ tokens_reported: true, cost_status: "no_pricing" })).toBe("无价目表");
    expect(usageCost({ tokens_reported: true, cost_status: "invalid_pricing" })).toBe("价目表非法");
    expect(usageCost({ tokens_reported: false })).toBe("不可计算");
  });

  it("formats relative time in both directions", () => {
    const now = Date.parse("2026-12-05T00:01:00Z");
    expect(relativeTime("2026-12-05T00:00:30Z", now)).toBe("30 秒前");
    expect(relativeTime("2026-12-05T00:02:00Z", now)).toBe("1 分钟后");
  });
});
