import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useI18nValue } from "../../Providers";
import { useAgentsStore } from "../../../state/agents";
import { useSessionsStore } from "../../../state/sessions";
import { useAuthStore } from "../../../state/auth";
import { useUiStore } from "../../../state/ui";
import { NewSessionDialog } from "./NewSessionDialog";

export function SessionList() {
  const { t } = useI18nValue();
  const sessions = useSessionsStore();
  const agents = useAgentsStore();
  const ui = useUiStore();
  const auth = useAuthStore();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");

  useEffect(() => {
    if (!auth.connected) return;
    const s = useSessionsStore.getState();
    if (!s.loaded && !s.loading) void s.load(true);
    void useAgentsStore.getState().load();
  }, [auth.connected]);

  function setStatus(status: string) {
    sessions.setFilter({ status });
    void useSessionsStore.getState().load(true);
  }

  function setAgent(agentId: string) {
    sessions.setFilter({ agent_id: agentId });
    void useSessionsStore.getState().load(true);
  }

  const visible = sessions.items.filter((session) => {
    const haystack = `${session.name ?? ""} ${session.key ?? ""} ${session.id}`.toLowerCase();
    return haystack.includes(query.toLowerCase());
  });

  return (
    <section className="acp-session-sidebar">
      <div className="acp-session-sidebar-head">
        <h2>{t("nav.sessions")}</h2>
        <button className="acp-button" type="button" data-testid="create-session" onClick={() => setOpen(true)}>{t("session.new")}</button>
      </div>
      <input
        className="acp-session-search"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        placeholder={t("nav.sessions")}
        aria-label={t("nav.sessions")}
      />
      <div className="acp-session-filters">
        <select
          aria-label={t("session.filterStatus")}
          value={sessions.filter.status}
          onChange={(event) => setStatus(event.target.value)}
        >
          <option value="">all</option>
          <option value="idle">idle</option>
          <option value="running">running</option>
          <option value="waiting">waiting</option>
          <option value="suspended">suspended</option>
          <option value="failed">failed</option>
          <option value="closed">closed</option>
        </select>
        <select
          aria-label={t("session.filterAgent")}
          value={sessions.filter.agent_id}
          onChange={(event) => setAgent(event.target.value)}
        >
          <option value="">all</option>
          {agents.items.map((agent) => (
            <option key={agent.id} value={agent.id}>{agent.name || agent.key}</option>
          ))}
        </select>
      </div>
      <ul className="acp-session-list">
        {visible.map((session) => (
          <li key={session.id}>
            <Link to={`/sessions/${session.id}`} onClick={() => ui.toggleSidebar(false)}>
              <span>
                <strong>{session.name || session.key || session.id}</strong>
                <span className="acp-mono">{session.status}{session.wait_reason ? ` · ${session.wait_reason}` : ""}</span>
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {visible.length === 0 && !sessions.loading ? <p>{t("common.empty")}</p> : null}
      {sessions.hasMore ? (
        <button className="acp-button" type="button" onClick={() => void sessions.loadMore()}>
          {t("common.loadMore")}
        </button>
      ) : null}
      {sessions.error ? <p role="alert">{sessions.error.title}</p> : null}
      {open ? <NewSessionDialog onClose={() => setOpen(false)} /> : null}
    </section>
  );
}
