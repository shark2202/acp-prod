export type Locale = "zh-CN" | "en-US";

export const locales: Locale[] = ["zh-CN", "en-US"];
export const defaultLocale: Locale = "zh-CN";
export const localeStorageKey = "acpweb.locale";

import { dictionaries } from "./dictionaries";

export { dictionaries };

export function interpolate(template: string, params: Record<string, string | number> = {}): string {
  return template.replace(/\{(\w+)\}/g, (match, key: string) => {
    const value = params[key];
    return value === undefined ? match : String(value);
  });
}

export function t(
  key: string,
  params: Record<string, string | number> = {},
  locale: Locale = defaultLocale,
): string {
  const template = dictionaries[locale][key] ?? dictionaries[defaultLocale][key] ?? key;
  return interpolate(template, params);
}

export function isLocale(value: string | null): value is Locale {
  return value === "zh-CN" || value === "en-US";
}
