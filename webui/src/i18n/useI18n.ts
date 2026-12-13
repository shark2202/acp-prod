import { useCallback, useMemo } from "react";
import { isLocale, localeStorageKey, t as translate, type Locale } from "./index";

export function useI18n(locale: Locale, setLocale: (next: Locale) => void) {
  const t = useCallback(
    (key: string, params: Record<string, string | number> = {}) => translate(key, params, locale),
    [locale],
  );

  const formatDate = useCallback(
    (iso: string | undefined, utc = false) => {
      if (!iso) return t("common.unknown");
      const ms = Date.parse(iso);
      if (!Number.isFinite(ms)) return iso;
      return new Intl.DateTimeFormat(locale, {
        dateStyle: "medium",
        timeStyle: "medium",
        timeZone: utc ? "UTC" : undefined,
      }).format(new Date(ms));
    },
    [locale, t],
  );

  const change = useCallback(
    (next: Locale) => {
      setLocale(next);
      try {
        localStorage.setItem(localeStorageKey, next);
      } catch {
        return;
      }
    },
    [setLocale],
  );

  return useMemo(
    () => ({ locale, setLocale: change, t, formatDate }),
    [change, formatDate, locale, t],
  );
}

export function loadLocale(): Locale {
  try {
    const saved = localStorage.getItem(localeStorageKey);
    return isLocale(saved) ? saved : "zh-CN";
  } catch {
    return "zh-CN";
  }
}
