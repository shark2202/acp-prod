import { createContext, useContext, type ReactNode } from "react";
import { useI18n } from "./useI18n";
import type { Locale } from "./index";

export interface I18nValue {
  locale: Locale;
  setLocale: (next: Locale) => void;
  t: (key: string, params?: Record<string, string | number>) => string;
  formatDate: (iso: string | undefined, utc?: boolean) => string;
}

const I18nContext = createContext<I18nValue | null>(null);

export function I18nProvider({
  locale,
  setLocale,
  children,
}: {
  locale: Locale;
  setLocale: (next: Locale) => void;
  children: ReactNode;
}) {
  const value = useI18n(locale, setLocale);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18nText(): I18nValue {
  const value = useContext(I18nContext);
  if (!value) throw new Error("I18nProvider is missing");
  return value;
}
