import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { loadTheme, saveTheme } from "../lib/storage";

export type ToastTone = "info" | "success" | "warning" | "danger";

export interface Toast {
  id: string;
  tone: ToastTone;
  message: string;
  detail?: string;
}

let counter = 0;

export const useUiStore = defineStore("ui", () => {
  const theme = ref<"light" | "dark" | "system">(loadTheme());
  const sidebarOpen = ref(false);
  const toasts = ref<Toast[]>([]);

  const resolvedTheme = computed(() => {
    if (theme.value !== "system") return theme.value;
    if (typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches) {
      return "dark";
    }
    return "light";
  });

  function applyTheme(): void {
    if (typeof document === "undefined") return;
    document.documentElement.dataset.theme = resolvedTheme.value;
  }

  function setTheme(next: "light" | "dark" | "system"): void {
    theme.value = next;
    saveTheme(next);
    applyTheme();
  }

  function toast(message: string, tone: ToastTone = "info", detail?: string): string {
    const id = `toast_${++counter}`;
    toasts.value.push({ id, tone, message, detail });
    const timeout = tone === "danger" ? 8000 : 4500;
    setTimeout(() => dismiss(id), timeout);
    return id;
  }

  function dismiss(id: string): void {
    toasts.value = toasts.value.filter((item) => item.id !== id);
  }

  function toggleSidebar(force?: boolean): void {
    sidebarOpen.value = force ?? !sidebarOpen.value;
  }

  return {
    theme,
    resolvedTheme,
    sidebarOpen,
    toasts,
    applyTheme,
    setTheme,
    toast,
    dismiss,
    toggleSidebar,
  };
});
