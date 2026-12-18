import { useEffect, type ReactNode } from "react";
import { I18nProvider, useI18nText } from "../i18n/context";
import { useUiStore } from "../state/ui";

export const useI18nValue = useI18nText;

export function AppProviders({ children }: { children: ReactNode }) {
  const locale = useUiStore((state) => state.locale);
  const setLocale = useUiStore((state) => state.setLocale);
  const resolved = useUiStore((state) => state.resolvedTheme());

  useEffect(() => {
    document.documentElement.dataset.theme = resolved;
  }, [resolved]);

  return (
    <I18nProvider locale={locale} setLocale={setLocale}>
      {children}
    </I18nProvider>
  );
}
