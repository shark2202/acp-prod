import { useEffect, useState } from "react";
import { useI18nValue } from "../../Providers";
import { useEscalationsStore } from "../../../state/escalations";
import { useUiStore } from "../../../state/ui";

export function EscalationList() {
  const { t, formatDate } = useI18nValue();
  const escalations = useEscalationsStore();
  const ui = useUiStore();
  const [drafts, setDrafts] = useState<Record<string, string>>({});

  useEffect(() => {
    void useEscalationsStore.getState().load("open");
  }, []);

  async function reply(id: string) {
    const text = drafts[id]?.trim();
    if (!text) return;
    try {
      await escalations.reply(id, text);
      setDrafts((current) => ({ ...current, [id]: "" }));
    } catch (error) {
      ui.toast(error instanceof Error ? error.message : String(error), "danger");
    }
  }

  return (
    <section className="acp-page">
      <h1>{t("escalation.title")}</h1>
      {escalations.error ? <p role="alert">{escalations.error.title}</p> : null}
      <ul className="acp-inbox-list">
        {escalations.items.map((item) => (
          <li key={item.id} className="acp-card" data-testid="escalation-card">
            <div>
              <strong>{item.kind}</strong>
              <span className="acp-mono">{item.status} · {formatDate(item.created_at)}</span>
            </div>
            <p>{item.question}</p>
            <textarea
              rows={3}
              placeholder={t("escalation.replyPlaceholder")}
              aria-label={t("escalation.reply")}
              value={drafts[item.id] ?? ""}
              onChange={(event) => setDrafts((current) => ({ ...current, [item.id]: event.target.value }))}
            />
            <button className="acp-button primary" type="button" data-testid="escalation-reply" onClick={() => void reply(item.id)} disabled={!drafts[item.id]?.trim() || escalations.replying.includes(item.id)}>
              {t("escalation.reply")}
            </button>
          </li>
        ))}
      </ul>
      {escalations.items.length === 0 && !escalations.loading ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
