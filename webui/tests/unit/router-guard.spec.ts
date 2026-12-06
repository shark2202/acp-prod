import { beforeEach, describe, expect, it } from "vitest";
import { createPinia, setActivePinia } from "pinia";
import router from "../../src/router";
import { useAuthStore } from "../../src/stores/auth";
import type { Principal } from "../../src/types";

function principal(scopes: string[]): Principal {
  return {
    workspace_id: "ws-1",
    environment_id: "env-1",
    scopes,
    kind: "user",
  };
}

async function goto(path: string) {
  await router.push(path);
  await router.isReady();
  return router.currentRoute.value;
}

describe("router guard", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
  });

  it("未连接访问受保护路径 -> 重定向到 connect 并带 next", async () => {
    const r = await goto("/sessions");
    expect(r.name).toBe("connect");
    expect(r.query.next).toBe("/sessions");
  });

  it("未连接访问不存在的路径 -> 落到 connect 而非 404", async () => {
    const r = await goto("/nonexistent");
    expect(r.name).toBe("connect");
    expect(r.query.next).toBe("/nonexistent");
  });

  it("已连接访问 /connect -> 弹回 overview", async () => {
    const auth = useAuthStore();
    auth.principal = principal(["*"]);
    auth.phase = "connected";
    const r = await goto("/connect");
    expect(r.name).toBe("overview");
  });

  it("已连接且只有 sessions:read -> 仍可进入 /approvals (无 scope 守卫)", async () => {
    const auth = useAuthStore();
    auth.principal = principal(["sessions:read"]);
    auth.phase = "connected";
    const r = await goto("/approvals");
    // 现状：守卫只查 connected，不查 scope，所以放行
    expect(r.name).toBe("approvals");
    // 同时 can() 明确判定无权限 —— 页面将渲染空壳
    expect(auth.can("approvals:read")).toBe(false);
  });

  it("零 scope 已连接 -> 所有视图均放行但无任何可用权限", async () => {
    const auth = useAuthStore();
    auth.principal = principal([]);
    auth.phase = "connected";
    const r = await goto("/settings");
    expect(r.name).toBe("settings");
    expect(auth.can("settings:read")).toBe(false);
    expect(auth.can("sessions:read")).toBe(false);
  });
});
