import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { ApiClient, normalizeBaseUrl } from "../lib/api";
import { friendlyError, type FriendlyError } from "../lib/errors";
import { hasScope } from "../lib/capabilities";
import {
  clearSessionToken,
  loadBaseUrl,
  loadRemember,
  loadSessionToken,
  saveBaseUrl,
  saveSessionToken,
} from "../lib/storage";
import type { Principal } from "../types";

export type AuthPhase = "disconnected" | "validating" | "connected" | "reauth";

export const useAuthStore = defineStore("auth", () => {
  const baseUrl = ref(loadBaseUrl());
  const token = ref("");
  const remember = ref(loadRemember());
  const principal = ref<Principal | null>(null);
  const phase = ref<AuthPhase>("disconnected");
  const error = ref<FriendlyError | null>(null);

  const connected = computed(() => phase.value === "connected" && !!principal.value);
  const scopes = computed(() => principal.value?.scopes ?? []);
  const workspace = computed(() => principal.value?.workspace_id ?? "");
  const environment = computed(() => principal.value?.environment_id ?? "");

  function can(scope: string): boolean {
    return hasScope(scopes.value, scope);
  }

  function client(): ApiClient {
    if (!token.value) throw new Error("未连接：缺少 token");
    return new ApiClient(baseUrl.value, token.value);
  }

  async function connect(input: { baseUrl: string; token: string; remember?: boolean }): Promise<void> {
    const nextBase = normalizeBaseUrl(input.baseUrl);
    const nextToken = input.token.trim();
    if (!nextToken) throw new Error("token 不能为空");
    phase.value = "validating";
    error.value = null;
    try {
      const probe = new ApiClient(nextBase, nextToken);
      const who = await probe.whoami();
      baseUrl.value = nextBase;
      token.value = nextToken;
      remember.value = input.remember ?? false;
      principal.value = who;
      saveBaseUrl(nextBase);
      saveSessionToken(nextToken, remember.value);
      phase.value = "connected";
    } catch (err) {
      const friendly = friendlyError(err);
      error.value = friendly;
      token.value = "";
      principal.value = null;
      phase.value = friendly.status === 401 ? "reauth" : "disconnected";
      throw err;
    }
  }

  async function restore(): Promise<boolean> {
    const saved = loadSessionToken();
    if (!saved) return false;
    try {
      await connect({ baseUrl: baseUrl.value || globalThis.location?.origin || "", token: saved, remember: true });
      return true;
    } catch {
      clearSessionToken();
      return false;
    }
  }

  function handleUnauthorized(): void {
    token.value = "";
    principal.value = null;
    phase.value = "reauth";
    error.value = {
      title: "凭据已失效",
      detail: "服务端返回 401，请重新输入 token。",
      code: "unauthorized",
      status: 401,
    };
    clearSessionToken();
  }

  function logout(): void {
    token.value = "";
    principal.value = null;
    phase.value = "disconnected";
    error.value = null;
    clearSessionToken();
  }

  function clearError(): void {
    error.value = null;
  }

  return {
    baseUrl,
    token,
    remember,
    principal,
    phase,
    error,
    connected,
    scopes,
    workspace,
    environment,
    can,
    client,
    connect,
    restore,
    handleUnauthorized,
    logout,
    clearError,
  };
});
