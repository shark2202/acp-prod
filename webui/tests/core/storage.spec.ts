import { describe, expect, it } from "vitest";
import {
  clearSessionToken,
  loadRemember,
  loadSessionToken,
  saveSessionToken,
} from "../../src/core/storage";

describe("token storage", () => {
  it("FR-UI-CONN2 NFR-UI-PRIV1 keeps tokens out of localStorage by default", () => {
    saveSessionToken("secret", false);
    expect(loadSessionToken()).toBe("");
    expect(loadRemember()).toBe(false);
    expect(localStorage.getItem("acpweb.token")).toBeNull();
  });

  it("FR-UI-CONN2 uses sessionStorage only when explicitly remembered", () => {
    saveSessionToken("secret", true);
    expect(loadSessionToken()).toBe("secret");
    expect(loadRemember()).toBe(true);
    expect(sessionStorage.getItem("acpweb.token")).toBe("secret");
    expect(localStorage.getItem("acpweb.token")).toBeNull();
    clearSessionToken();
    expect(loadSessionToken()).toBe("");
  });
});
