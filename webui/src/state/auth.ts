import { create } from "zustand";
import { ApiClient, normalizeBaseUrl } from "../core/api";
import { hasScope } from "../core/capabilities";
import { friendlyError, type FriendlyError } from "../core/errors";
import {
  clearSessionToken,
  loadBaseUrl,
  loadRemember,
  loadSessionToken,
  saveBaseUrl,
  saveSessionToken,
} from "../core/storage";
import type { Principal } from "../core/types";

export type AuthPhase = "disconnected" | "validating" | "connected" | "reauth";

interface ConnectInput {
  baseUrl: string;
  token: string;
  remember?: boolean;
}

interface AuthState {
  baseUrl: string;
  token: string;
  remember: boolean;
  principal: Principal | null;
  phase: AuthPhase;
  error: FriendlyError | null;
  connected: boolean;
  scopes: string[];
  workspace: string;
  environment: string;
  can: (scope: string) => boolean;
  client: () => ApiClient;
  connect: (input: ConnectInput) => Promise<void>;
  restore: () => Promise<boolean>;
  handleUnauthorized: () => void;
  logout: () => void;
  clearError: () => void;
}

export const useAuthStore = create<AuthState>((set, get) => ({
  baseUrl: loadBaseUrl(),
  token: "",
  remember: loadRemember(),
  principal: null,
  phase: "disconnected",
  error: null,
  connected: false,
  scopes: [],
  workspace: "",
  environment: "",

  can: (scope) => hasScope(get().scopes, scope),

  client: () => {
    const { baseUrl, token } = get();
    if (!token) throw new Error("Not connected: missing token");
    return new ApiClient(baseUrl, token);
  },

  connect: async (input) => {
    const nextBase = normalizeBaseUrl(input.baseUrl);
    const nextToken = input.token.trim();
    if (!nextToken) throw new Error("Token must not be empty");
    set({ phase: "validating", error: null });
    try {
      const probe = new ApiClient(nextBase, nextToken);
      const who = await probe.whoami();
      saveBaseUrl(nextBase);
      saveSessionToken(nextToken, input.remember ?? false);
      set({
        baseUrl: nextBase,
        token: nextToken,
        remember: input.remember ?? false,
        principal: who,
        phase: "connected",
        connected: true,
        error: null,
        scopes: who.scopes ?? [],
        workspace: who.workspace_id ?? "",
        environment: who.environment_id ?? "",
      });
    } catch (error) {
      const friendly = friendlyError(error);
      set({
        token: "",
        principal: null,
        phase: friendly.status === 401 ? "reauth" : "disconnected",
        connected: false,
        error: friendly,
        scopes: [],
        workspace: "",
        environment: "",
      });
      throw error;
    }
  },

  restore: async () => {
    const saved = loadSessionToken();
    if (!saved) return false;
    try {
      await get().connect({
        baseUrl: get().baseUrl || globalThis.location?.origin || "",
        token: saved,
        remember: true,
      });
      return true;
    } catch {
      clearSessionToken();
      return false;
    }
  },

  handleUnauthorized: () => {
    clearSessionToken();
    set({
      token: "",
      principal: null,
      phase: "reauth",
      connected: false,
      scopes: [],
      workspace: "",
      environment: "",
      error: {
        title: "Credentials expired",
        detail: "The server returned 401. Enter a token again.",
        code: "unauthorized",
        status: 401,
      },
    });
  },

  logout: () => {
    clearSessionToken();
    set({
      token: "",
      principal: null,
      phase: "disconnected",
      connected: false,
      error: null,
      scopes: [],
      workspace: "",
      environment: "",
    });
  },

  clearError: () => set({ error: null }),
}));
