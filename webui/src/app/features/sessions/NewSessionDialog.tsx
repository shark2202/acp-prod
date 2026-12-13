import { useEffect, useState } from "react";
import { useI18nValue } from "../../Providers";
import { useAgentsStore } from "../../../state/agents";
import { useSessionsStore } from "../../../state/sessions";
import { useUiStore } from "../../../state/ui";

export function NewSessionDialog({ onClose }: { onClose: () => void }) {
  const { t } = useI18nValue();
  const agents = useAgentsStore();
  const sessions = useSessionsStore();
  const ui = useUiStore();
  const [agent, setAgent] = useState(agents.items[0]?.key ?? "");
  const [name, setName] = useState("");
  const [workdir, setWorkdir] = useState("");
  const [permission, setPermission] = useState("approve-reads");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!agent && agents.items[0]) setAgent(agents.items[0].key);
  }, [agent, agents.items]);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await sessions.create({
        agent,
        name: name || undefined,
        workdir: workdir || undefined,
        permission_policy: permission,
      });
      ui.toast(t("session.create.submit"), "success");
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="acp-dialog-backdrop" role="presentation" onClick={onClose}>
      <form
        className="acp-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={t("session.create.title")}
        onClick={(event) => event.stopPropagation()}
        onSubmit={submit}
      >
        <h2>{t("session.create.title")}</h2>
        <label>
          <span>{t("session.create.agent")}</span>
          <select data-testid="agent-select" value={agent} onChange={(event) => setAgent(event.target.value)}>
            {agents.items.map((item) => (
              <option key={item.id} value={item.key}>{item.name || item.key}</option>
            ))}
          </select>
        </label>
        <label>
          <span>{t("session.create.name")}</span>
          <input data-testid="session-name" value={name} onChange={(event) => setName(event.target.value)} />
        </label>
        <label>
          <span>{t("session.create.workdir")}</span>
          <input value={workdir} onChange={(event) => setWorkdir(event.target.value)} />
        </label>
        <label>
          <span>{t("session.create.permission")}</span>
          <select value={permission} onChange={(event) => setPermission(event.target.value)}>
            <option value="approve-all">approve-all</option>
            <option value="approve-reads">approve-reads</option>
            <option value="deny-all">deny-all</option>
          </select>
        </label>
        {error ? <p role="alert">{error}</p> : null}
        <div className="acp-dialog-actions">
          <button className="acp-button" type="button" onClick={onClose}>{t("common.cancel")}</button>
          <button className="acp-button primary" type="submit" data-testid="create-submit" disabled={busy || !agent}>
            {t("session.create.submit")}
          </button>
        </div>
      </form>
    </div>
  );
}
