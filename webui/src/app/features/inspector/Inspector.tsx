import { useI18nValue } from "../../Providers";
import { redactEvent } from "../events/redact";
import { useApprovalsStore } from "../../../state/approvals";
import { useEscalationsStore } from "../../../state/escalations";
import { useEventsStore } from "../../../state/events";
import { useInspectorStore, type InspectorTab } from "../../../state/inspector";
import { useSessionsStore } from "../../../state/sessions";
import { useUiStore } from "../../../state/ui";
import { asText, formatUtc, usageCost, usageText } from "../../../core/format";

export function Inspector({ sessionId }: { sessionId: string }) {
  const { t } = useI18nValue();
  const inspector = useInspectorStore();
  const sessions = useSessionsStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const events = useEventsStore();
  const ui = useUiStore();
  const session = sessions.current?.id === sessionId ? sessions.current : sessions.items.find((item) => item.id === sessionId);
  const tabs: Array<{ id: InspectorTab; label: string }> = [
    { id: "details", label: t("session.title") },
    { id: "approvals", label: t("approval.title") },
    { id: "escalations", label: t("escalation.title") },
    { id: "events", label: t("events.title") },
    { id: "usage", label: t("session.usage") },
  ];

  if (!inspector.open) return null;

  return (
    <aside className="acp-inspector" aria-label={t("session.title")}>
      <div className="acp-inspector-tabs" role="tablist">
        {tabs.map((tab) => (
          <button
            key={tab.id}
            role="tab"
            type="button"
            aria-selected={inspector.tab === tab.id}
            className={inspector.tab === tab.id ? "active" : ""}
            onClick={() => inspector.setTab(tab.id)}
          >
            {tab.label}
          </button>
        ))}
        <button type="button" className="acp-button" onClick={() => inspector.setOpen(false)}>{t("common.close")}</button>
      </div>
      <div className="acp-inspector-body">
        {inspector.tab === "details" && session ? (
          <dl className="acp-identity">
            <dt>{t("session.status")}</dt><dd>{session.status}</dd>
            <dt>wait_reason</dt><dd>{session.wait_reason ?? t("common.unknown")}</dd>
            <dt>{t("session.agent")}</dt><dd>{session.agent_id}</dd>
            <dt>{t("session.workdir")}</dt><dd>{session.workdir ?? t("common.unknown")}</dd>
            <dt>{t("session.permission")}</dt><dd>{session.permission_policy ?? t("common.unknown")}</dd>
            <dt>{t("session.supervision")}</dt><dd>{String(session.supervision_enabled ?? false)}</dd>
            <dt>{t("session.usage")}</dt><dd data-testid="session-usage">{usageText(session.usage, t)} / {usageCost(session.usage, t)}</dd>
            <dt>metadata</dt><dd><pre>{asText(session.metadata ?? {})}</pre></dd>
          </dl>
        ) : null}
        {inspector.tab === "approvals" ? (
          <ul className="acp-inspector-list">
            {approvals.items.filter((item) => item.session_id === sessionId).map((item) => (
              <li key={item.id}>
                <strong>{item.kind}</strong>
                <span className="acp-mono">{item.status}</span>
                {item.status === "pending" ? (
                  <span className="acp-genui-actions">
                    <button className="acp-button primary" type="button" onClick={() => void approvals.decide(item.id, "approve").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.approve")}</button>
                    <button className="acp-button" type="button" onClick={() => void approvals.decide(item.id, "deny").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.deny")}</button>
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        ) : null}
        {inspector.tab === "escalations" ? (
          <ul className="acp-inspector-list">
            {escalations.items.filter((item) => item.session_id === sessionId).map((item) => (
              <li key={item.id}>
                <strong>{item.kind}</strong>
                <span className="acp-mono">{item.status}</span>
                <p>{item.question}</p>
              </li>
            ))}
          </ul>
        ) : null}
        {inspector.tab === "events" ? (
          <ul className="acp-inspector-list">
            {events.buffer.filter((event) => event.session_id === sessionId).slice(0, 50).map((event) => (
              <li key={event.id}>
                <strong>{event.type}</strong>
                <span className="acp-mono">{formatUtc(event.occurred_at)}</span>
                <pre>{asText(redactEvent(event.data))}</pre>
              </li>
            ))}
          </ul>
        ) : null}
        {inspector.tab === "usage" ? (
          <dl className="acp-identity">
            <dt>input</dt><dd>{usageText(session?.usage, t)}</dd>
            <dt>cost</dt><dd>{usageCost(session?.usage, t)}</dd>
            <dt>active</dt><dd>{session?.usage?.active_minutes ?? t("common.unknown")}</dd>
          </dl>
        ) : null}
      </div>
    </aside>
  );
}
