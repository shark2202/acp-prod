import { Link } from "react-router-dom";
import { useI18nValue } from "../Providers";

export function NotFoundView() {
  const { t } = useI18nValue();
  return (
    <section className="acp-page">
      <h1>404</h1>
      <p>{t("common.notFound")}</p>
      <Link to="/">{t("common.backOverview")}</Link>
    </section>
  );
}
