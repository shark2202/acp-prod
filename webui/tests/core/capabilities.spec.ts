import { describe, expect, it } from "vitest";
import { hasScope, KNOWN_GAPS } from "../../src/core/capabilities";

describe("capabilities", () => {
  it("FR-UI-CONN5 matches exact and wildcard scopes", () => {
    expect(hasScope(["sessions:read"], "sessions:read")).toBe(true);
    expect(hasScope(["sessions:*"], "sessions:write")).toBe(true);
    expect(hasScope(["admin:*"], "approvals:write")).toBe(true);
    expect(hasScope(["*"], "config:write")).toBe(true);
    expect(hasScope(["sessions:read"], "turns:write")).toBe(false);
    expect(hasScope([], "sessions:read")).toBe(false);
  });

  it("FR-UI-CONN5 registers known runtime gaps", () => {
    expect(KNOWN_GAPS.streaming?.gap).toBe("G-01");
    expect(KNOWN_GAPS.websocket?.gap).toBe("G-03");
    expect(KNOWN_GAPS.transcript?.gap).toBe("G-02");
  });
});
