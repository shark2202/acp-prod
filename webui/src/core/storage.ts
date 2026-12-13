const TOKEN_KEY = "acpweb.token";
const BASE_KEY = "acpweb.base";
const REMEMBER_KEY = "acpweb.remember";
const THEME_KEY = "acpweb.theme";

function safeSession(): Storage | null {
  try {
    return globalThis.sessionStorage ?? null;
  } catch {
    return null;
  }
}

function safeLocal(): Storage | null {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

export function loadSessionToken(): string {
  return safeSession()?.getItem(TOKEN_KEY) ?? "";
}

export function saveSessionToken(token: string, remember: boolean): void {
  const storage = safeSession();
  if (!storage) return;
  if (remember) storage.setItem(TOKEN_KEY, token);
  else storage.removeItem(TOKEN_KEY);
  storage.setItem(REMEMBER_KEY, remember ? "1" : "0");
}

export function clearSessionToken(): void {
  const storage = safeSession();
  if (!storage) return;
  storage.removeItem(TOKEN_KEY);
  storage.removeItem(REMEMBER_KEY);
}

export function loadRemember(): boolean {
  return safeSession()?.getItem(REMEMBER_KEY) === "1";
}

export function saveBaseUrl(baseUrl: string): void {
  safeLocal()?.setItem(BASE_KEY, baseUrl);
}

export function loadBaseUrl(): string {
  return safeLocal()?.getItem(BASE_KEY) ?? "";
}

export function loadTheme(): "light" | "dark" | "system" {
  const value = safeLocal()?.getItem(THEME_KEY);
  return value === "light" || value === "dark" ? value : "system";
}

export function saveTheme(theme: "light" | "dark" | "system"): void {
  safeLocal()?.setItem(THEME_KEY, theme);
}

export function loadPreference(key: string): string | null {
  return safeLocal()?.getItem(key) ?? null;
}

export function savePreference(key: string, value: string): void {
  safeLocal()?.setItem(key, value);
}
