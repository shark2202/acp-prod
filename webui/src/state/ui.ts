import { create } from "zustand";
import { loadTheme, saveTheme } from "../core/storage";
import type { Locale } from "../i18n";
import { localeStorageKey } from "../i18n";
import { loadLocale } from "../i18n/useI18n";

export type ToastTone = "info" | "success" | "warning" | "danger";

export interface Toast {
  id: string;
  tone: ToastTone;
  message: string;
  detail?: string;
}

export type ThemePreference = "light" | "dark" | "system";

let counter = 0;

interface UiState {
  theme: ThemePreference;
  locale: Locale;
  sidebarOpen: boolean;
  inspectorOpen: boolean;
  toasts: Toast[];
  resolvedTheme: () => "light" | "dark";
  setTheme: (next: ThemePreference) => void;
  setLocale: (next: Locale) => void;
  toggleSidebar: (force?: boolean) => void;
  toggleInspector: (force?: boolean) => void;
  toast: (message: string, tone?: ToastTone, detail?: string) => string;
  dismiss: (id: string) => void;
}

function resolveTheme(theme: ThemePreference): "light" | "dark" {
  if (theme !== "system") return theme;
  if (typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches) {
    return "dark";
  }
  return "light";
}

export const useUiStore = create<UiState>((set, get) => ({
  theme: loadTheme(),
  locale: loadLocale(),
  sidebarOpen: false,
  inspectorOpen: true,
  toasts: [],

  resolvedTheme: () => resolveTheme(get().theme),

  setTheme: (next) => {
    saveTheme(next);
    set({ theme: next });
    if (typeof document !== "undefined") {
      document.documentElement.dataset.theme = resolveTheme(next);
    }
  },

  setLocale: (next) => {
    set({ locale: next });
    try {
      localStorage.setItem(localeStorageKey, next);
    } catch {
      return;
    }
  },

  toggleSidebar: (force) => set((state) => ({ sidebarOpen: force ?? !state.sidebarOpen })),
  toggleInspector: (force) => set((state) => ({ inspectorOpen: force ?? !state.inspectorOpen })),

  toast: (message, tone = "info", detail) => {
    const id = `toast_${++counter}`;
    set((state) => ({ toasts: [...state.toasts, { id, tone, message, detail }] }));
    const timeout = tone === "danger" ? 8000 : 4500;
    setTimeout(() => get().dismiss(id), timeout);
    return id;
  },

  dismiss: (id) => set((state) => ({ toasts: state.toasts.filter((item) => item.id !== id) })),
}));
