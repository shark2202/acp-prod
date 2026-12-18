import { useState } from "react";
import { Navigate, useLocation } from "react-router-dom";
import { useI18nValue } from "../Providers";
import { useAuthStore } from "../../state/auth";
import { useUiStore } from "../../state/ui";

export function ConnectView() {
  const { t, locale, setLocale } = useI18nValue();
  const auth = useAuthStore();
  const ui = useUiStore();
  const location = useLocation();
  const [baseUrl, setBaseUrl] = useState(auth.baseUrl || globalThis.location?.origin || "");
  const [token, setToken] = useState("");
  const [remember, setRemember] = useState(auth.remember);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const next = (location.state as { next?: string } | null)?.next ?? "/";

  if (auth.connected) return <Navigate to={next} replace />;

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await auth.connect({ baseUrl, token, remember });
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="acp-connect">
      <form className="acp-connect-card" onSubmit={submit}>
        <h1>{t("connect.title")}</h1>
        <label>
          <span>{t("connect.baseUrl")}</span>
          <input value={baseUrl} onChange={(event) => setBaseUrl(event.target.value)} placeholder="http://127.0.0.1:8080" />
        </label>
        <label>
          <span>{t("connect.token")}</span>
          <input
            data-testid="token"
            aria-label={t("connect.token")}
            type="password"
            value={token}
            onChange={(event) => setToken(event.target.value)}
            autoComplete="off"
          />
        </label>
        <label className="acp-check">
          <input type="checkbox" checked={remember} onChange={(event) => setRemember(event.target.checked)} />
          <span>{t("connect.remember")}</span>
        </label>
        <div className="acp-connect-actions">
          <button className="acp-button primary" type="submit" data-testid="connect-submit" disabled={busy}>
            {busy ? t("connect.connecting") : t("connect.submit")}
          </button>
          <select value={locale} onChange={(event) => setLocale(event.target.value as "zh-CN" | "en-US")} aria-label={t("common.language")}>
            <option value="zh-CN">中文</option>
            <option value="en-US">English</option>
          </select>
          <button className="acp-button" type="button" onClick={() => ui.setTheme(ui.theme === "dark" ? "light" : "dark")}>
            {t("common.theme")}
          </button>
        </div>
        {error || auth.error ? (
          <div className="acp-error" role="alert">
            <strong>{auth.error?.title ?? error ?? t("error.network")}</strong>
            {auth.error?.detail ? <p>{auth.error.detail}</p> : null}
            {auth.error?.requestId ? <p className="acp-mono">request_id {auth.error.requestId}</p> : null}
            {auth.error?.code === "network_error" ? <p>{t("connect.networkHint")}</p> : null}
          </div>
        ) : null}
        {auth.connected ? (
          <dl className="acp-identity">
            <dt>{t("connect.workspace")}</dt>
            <dd>{auth.workspace}</dd>
            <dt>{t("connect.environment")}</dt>
            <dd>{auth.environment}</dd>
            <dt>{t("connect.scopes")}</dt>
            <dd>{auth.scopes.join(", ")}</dd>
          </dl>
        ) : null}
      </form>
    </main>
  );
}
