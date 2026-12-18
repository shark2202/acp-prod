import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useI18nValue } from "../Providers";
import { Composer } from "../features/chat/Composer";
import { ConfirmDialog } from "../features/chat/ConfirmDialog";
import { NativeActionStrip } from "../features/chat/NativeActionStrip";
import { TurnList } from "../features/chat/TurnList";
import { useSessionData } from "../features/chat/useSessionData";
import { Inspector } from "../features/inspector/Inspector";
import { OpenUITheme } from "../OpenUITheme";
import { AcpUiProvider } from "../../openui/acpContext";
import { createToolProvider, handleGeneratedAction } from "../../openui/actions";
import { useApprovalsStore } from "../../state/approvals";
import { useAuthStore } from "../../state/auth";
import { useEscalationsStore } from "../../state/escalations";
import { useInspectorStore, type InspectorTab } from "../../state/inspector";
import { useSessionsStore } from "../../state/sessions";
import { useTurnsStore } from "../../state/turns";
import { useUiStore } from "../../state/ui";

type ConfirmAction = { title: string; message: string; tone?: "default" | "danger"; run: () => Promise<void> };

export function SessionView() {
  const { id = "" } = useParams();
  const { t } = useI18nValue();
  const auth = useAuthStore();
  const sessions = useSessionsStore();
  const turns = useTurnsStore();
  const ui = useUiStore();
  const [confirm, setConfirm] = useState<ConfirmAction | null>(null);
  useSessionData(id);

  const navigate = useNavigate();
  const approvalsStore = useApprovalsStore();
  const escalationsStore = useEscalationsStore();
  const authState = useAuthStore();
  const inspectorOpen = useInspectorStore((state) => state.open);
  const toolProvider = createToolProvider(() => authState.client(), authState.can);

  const acpActions = {
    decideApproval: (approvalId: string, decision: "approve" | "deny") =>
      approvalsStore.decide(approvalId, decision),
    replyEscalation: (escalationId: string, text: string) =>
      escalationsStore.reply(escalationId, text),
    openSession: (sessionId: string) => navigate(`/sessions/${sessionId}`),
    openInspector: (tab: InspectorTab) => useInspectorStore.getState().setTab(tab),
    sendMessage: (text: string) => void turns.send(id, text),
    toast: ui.toast,
  };

  const session = sessions.current?.id === id ? sessions.current : sessions.items.find((item) => item.id === id) ?? null;
  const list = turns.turnsFor(id);
  const running = list.find((turn) => turn.status === "running" || turn.status === "queued");
  const canTurns = auth.can("turns:write");
  const canSessions = auth.can("sessions:write");
  const closed = session?.status === "closed";

  async function send(text: string, generative: boolean, idempotencyKey: string): Promise<void> {
    await turns.send(id, text, idempotencyKey);
    void generative;
  }

  function ask(title: string, message: string, run: () => Promise<void>, tone: "default" | "danger" = "default") {
    setConfirm({ title, message, tone, run });
  }

  return (
    <OpenUITheme>
      <AcpUiProvider actions={acpActions}>
      <section className="acp-page acp-session-page">
      <header className="acp-page-head">
        <div>
          <h1>{session?.name || session?.key || id}</h1>
          <p className="acp-mono" data-testid="session-status">{session?.id || id} · {session?.status ?? t("common.unknown")}</p>
        </div>
        <div className="acp-page-actions">
          <button className="acp-button" type="button" onClick={() => void sessions.open(id)}>{t("session.refresh")}</button>
          <button
            className="acp-button"
            type="button"
            onClick={() => useInspectorStore.getState().setOpen(!useInspectorStore.getState().open)}
          >
            {t("session.title")}
          </button>
          {canSessions && session ? (
            <>
              <button
                className="acp-button"
                type="button"
                onClick={() =>
                  ask(
                    session.status === "suspended" ? t("session.resume") : t("session.suspend"),
                    session.status === "suspended" ? t("session.resume") : t("session.suspend"),
                    () => (session.status === "suspended" ? sessions.resume(id) : sessions.suspend(id)),
                  )
                }
              >
                {session.status === "suspended" ? t("session.resume") : t("session.suspend")}
              </button>
              <button
                className="acp-button"
                type="button"
                onClick={() => ask(t("session.park"), t("session.park"), () => sessions.park(id))}
              >
                {t("session.park")}
              </button>
              <button
                className="acp-button"
                type="button"
                onClick={() => ask(t("session.complete"), t("session.complete"), () => sessions.complete(id))}
              >
                {t("session.complete")}
              </button>
              <button
                className="acp-button danger"
                type="button"
                onClick={() => ask(t("session.delete"), t("session.delete"), () => sessions.remove(id), "danger")}
              >
                {t("session.delete")}
              </button>
            </>
          ) : null}
        </div>
      </header>

      {sessions.currentError ? <p className="acp-error" role="alert">{sessions.currentError.title}</p> : null}
      {turns.state(id).error ? <p className="acp-error" role="alert">{turns.state(id).error?.title}</p> : null}
      <div className={`acp-session-layout${inspectorOpen ? "" : " inspector-closed"}`}>
        <div className="acp-session-chat">
          <NativeActionStrip sessionId={id} />
          <TurnList
            turns={list}
            toolProvider={toolProvider}
            onAction={(event) => void handleGeneratedAction(event, acpActions)}
          />
          {turns.state(id).loading && list.length === 0 ? <p className="acp-meta">{t("common.loading")}</p> : null}
          {list.length === 0 && !turns.state(id).loading ? <p className="acp-meta">{t("session.empty")}</p> : null}
          <Composer
            sessionId={id}
            disabled={!canTurns || closed}
            running={!!running}
            onSend={send}
            onCancel={() => {
              if (running) void turns.cancel(running.id).catch((error) => ui.toast(String(error), "danger"));
            }}
          />
        </div>
        <Inspector sessionId={id} />
      </div>
      {confirm ? (
        <ConfirmDialog
          title={confirm.title}
          message={confirm.message}
          tone={confirm.tone}
          onClose={() => setConfirm(null)}
          onConfirm={async () => {
            try {
              await confirm.run();
              setConfirm(null);
            } catch (error) {
              ui.toast(error instanceof Error ? error.message : String(error), "danger");
            }
          }}
        />
      ) : null}
      </section>
      </AcpUiProvider>
    </OpenUITheme>
  );
}
