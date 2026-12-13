import { useEffect } from "react";
import { useI18nValue } from "../Providers";
import { useAgentsStore } from "../../state/agents";

export function AgentsView() {
  const { t } = useI18nValue();
  const agents = useAgentsStore();

  useEffect(() => {
    void useAgentsStore.getState().load();
  }, []);

  return (
    <section className="acp-page">
      <h1>{t("nav.agents")}</h1>
      {agents.error ? <p role="alert">{agents.error.title}</p> : null}
      <ul className="acp-inspector-list">
        {agents.items.map((agent) => (
          <li key={agent.id} className="acp-card">
            <div>
              <strong>{agent.name || agent.key}</strong>
              <span className="acp-mono">{agent.id}</span>
            </div>
            <p className="acp-meta">
              {agent.status ?? t("common.unknown")} · {agent.access_mode ?? t("common.unknown")} · {agent.adapter ?? t("common.unknown")}
            </p>
            {agent.last_error ? <p className="acp-error">{agent.last_error}</p> : null}
            <strong>capabilities</strong>
            <ul>
              {Object.keys(agent.capabilities ?? {}).map((key) => (
                <li key={key}>{key}</li>
              ))}
            </ul>
            <pre>{JSON.stringify(agent.capabilities ?? {}, null, 2)}</pre>
          </li>
        ))}
      </ul>
      {agents.items.length === 0 && agents.loading ? <p>{t("common.loading")}</p> : null}
      {agents.items.length === 0 && !agents.loading ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
