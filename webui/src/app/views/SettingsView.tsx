import { useI18nValue } from "../Providers";
import { useAuthStore } from "../../state/auth";
import { useUiStore } from "../../state/ui";

export function SettingsView() {
  const { t, locale, setLocale } = useI18nValue();
  const auth = useAuthStore();
  const ui = useUiStore();

  return (
    <section className="acp-page">
      <h1>{t("settings.title")}</h1>
      <dl className="acp-identity">
        <dt>{t("connect.workspace")}</dt><dd>{auth.workspace}</dd>
        <dt>{t("connect.environment")}</dt><dd>{auth.environment}</dd>
        <dt>{t("connect.scopes")}</dt><dd>{auth.scopes.join(", ")}</dd>
        <dt>{t("settings.version")}</dt><dd>{__APP_VERSION__}</dd>
      </dl>
      <label className="acp-check">
        <span>{t("common.language")}</span>
        <select value={locale} onChange={(event) => setLocale(event.target.value as "zh-CN" | "en-US")}>
          <option value="zh-CN">中文</option>
          <option value="en-US">English</option>
        </select>
      </label>
      <label className="acp-check">
        <span>{t("common.theme")}</span>
        <select value={ui.theme} onChange={(event) => ui.setTheme(event.target.value as "light" | "dark" | "system")}>
          <option value="system">system</option>
          <option value="light">light</option>
          <option value="dark">dark</option>
        </select>
      </label>
      <button className="acp-button danger" type="button" onClick={() => auth.logout()}>{t("common.logout")}</button>
    </section>
  );
}
