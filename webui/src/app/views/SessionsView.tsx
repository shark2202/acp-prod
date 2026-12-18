import { useI18nValue } from "../Providers";
import { SessionList } from "../features/sessions/SessionList";

export function SessionsView() {
  const { t } = useI18nValue();
  return (
    <section className="acp-page">
      <h1>{t("nav.sessions")}</h1>
      <SessionList />
    </section>
  );
}
