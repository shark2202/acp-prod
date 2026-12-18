import { useI18nValue } from "../Providers";

export function SessionsView() {
  const { t } = useI18nValue();
  return (
    <section className="acp-page">
      <h1>{t("nav.sessions")}</h1>
      <p>{t("session.empty")}</p>
    </section>
  );
}
