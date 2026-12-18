import { useEffect } from "react";
import { useI18nValue } from "../../Providers";
import { formatCountdown } from "../../../core/format";
import { useApprovalsStore } from "../../../state/approvals";
import { useUiStore } from "../../../state/ui";

export function ApprovalList() {
  const { t } = useI18nValue();
  const approvals = useApprovalsStore();
  const ui = useUiStore();

  useEffect(() => {
    void useApprovalsStore.getState().load("pending");
  }, []);

  return (
    <section className="acp-page">
      <h1>{t("approval.pending")}</h1>
      {approvals.error ? <p role="alert">{approvals.error.title}</p> : null}
      <ul className="acp-inbox-list">
        {approvals.items.map((item) => (
          <li key={item.id} className="acp-card" data-testid="approval-card">
            <div>
              <strong>{item.kind}</strong>
              <span className="acp-mono">{item.id}</span>
            </div>
            <p className="acp-meta">{JSON.stringify(item.request ?? {})}</p>
            <p className="acp-meta">{formatCountdown(item.expires_at)}</p>
            <div className="acp-genui-actions">
              <button className="acp-button primary" type="button" data-testid="approve" disabled={approvals.deciding.includes(item.id)} onClick={() => void approvals.decide(item.id, "approve").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.approve")}</button>
              <button className="acp-button" type="button" data-testid="deny" disabled={approvals.deciding.includes(item.id)} onClick={() => void approvals.decide(item.id, "deny").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.deny")}</button>
            </div>
          </li>
        ))}
      </ul>
      {approvals.items.length === 0 && !approvals.loading ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
