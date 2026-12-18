import { useEffect, useRef } from "react";
import { Link } from "react-router-dom";
import { useI18nValue } from "../Providers";
import { useApprovalsStore } from "../../state/approvals";
import { useConnectionStore } from "../../state/connection";
import { useEscalationsStore } from "../../state/escalations";
import { useSessionsStore } from "../../state/sessions";

export function HomeView() {
  const { t } = useI18nValue();
  const sessions = useSessionsStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const connection = useConnectionStore();

  const requested = useRef(false);

  useEffect(() => {
    if (requested.current) return;
    requested.current = true;
    if (!sessions.loaded && !sessions.loading) void sessions.load(true);
    if (!approvals.loaded && !approvals.loading) void approvals.load("pending");
    if (!escalations.loaded && !escalations.loading) void escalations.load("open");
  }, [approvals, escalations, sessions]);

  const waiting = sessions.items.filter((session) => session.status === "waiting").length;
  const pendingApprovals = approvals.items.filter((item) => item.status === "pending").length;
  const openEscalations = escalations.openCount();

  return (
    <section className="acp-page">
      <h1>{t("home.title")}</h1>
      <div className="acp-attention">
        <Link className="acp-card" to="/sessions">
          <span>{t("home.waiting")}</span>
          <strong>{waiting}</strong>
        </Link>
        <Link className="acp-card" to="/inbox/approvals">
          <span>{t("home.approvals")}</span>
          <strong>{pendingApprovals}</strong>
        </Link>
        <Link className="acp-card" to="/inbox/escalations">
          <span>{t("home.escalations")}</span>
          <strong>{openEscalations}</strong>
        </Link>
        <div className="acp-card">
          <span>{t("home.health")}</span>
          <strong>{t(connection.statusText())}</strong>
        </div>
      </div>
      <h2>{t("home.recent")}</h2>
      <ul className="acp-session-list">
        {sessions.items.slice(0, 10).map((session) => (
          <li key={session.id}>
            <Link to={`/sessions/${session.id}`}>
              <strong>{session.name || session.key || session.id}</strong>
              <span className="acp-mono">{session.status}</span>
            </Link>
          </li>
        ))}
      </ul>
      {sessions.items.length === 0 ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
