import { useState } from "react";
import { useI18nValue } from "../../Providers";
import { useApprovalsStore } from "../../../state/approvals";
import { useEscalationsStore } from "../../../state/escalations";
import { useUiStore } from "../../../state/ui";

export function NativeActionStrip({ sessionId }: { sessionId: string }) {
  const { t } = useI18nValue();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const ui = useUiStore();
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const pending = approvals.items.filter((item) => item.session_id === sessionId && item.status === "pending");
  const open = escalations.items.filter(
    (item) => item.session_id === sessionId && ["open", "awaiting_reply", "notifying", "nudged"].includes(item.status),
  );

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

  if (pending.length === 0 && open.length === 0) return null;

  return (
    <section className="acp-native-actions" data-testid="native-actions" aria-label={t("approval.title")}>
      {pending.map((approval) => (
        <div className="acp-native-action" key={approval.id}>
          <strong>{approval.kind}</strong>
          <span className="acp-mono">{approval.id}</span>
          <button className="acp-button primary" type="button" onClick={() => void approvals.decide(approval.id, "approve").catch((error) => ui.toast(String(error), "danger"))}>
            {t("approval.approve")}
          </button>
          <button className="acp-button" type="button" onClick={() => void approvals.decide(approval.id, "deny").catch((error) => ui.toast(String(error), "danger"))}>
            {t("approval.deny")}
          </button>
        </div>
      ))}
      {open.map((escalation) => (
        <div className="acp-native-action" key={escalation.id}>
          <strong>{escalation.kind}</strong>
          <span>{escalation.question}</span>
          <textarea
            rows={2}
            aria-label={t("escalation.reply")}
            placeholder={t("escalation.replyPlaceholder")}
            value={drafts[escalation.id] ?? ""}
            onChange={(event) =>
              setDrafts((current) => ({ ...current, [escalation.id]: event.target.value }))
            }
          />
          <button
            className="acp-button"
            type="button"
            onClick={() => void reply(escalation.id)}
            disabled={!drafts[escalation.id]?.trim() || escalations.replying.includes(escalation.id)}
          >
            {t("escalation.reply")}
          </button>
        </div>
      ))}
    </section>
  );
}
