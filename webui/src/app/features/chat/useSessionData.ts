import { useEffect } from "react";
import { useApprovalsStore } from "../../../state/approvals";
import { useAuthStore } from "../../../state/auth";
import { useEscalationsStore } from "../../../state/escalations";
import { useEventsStore } from "../../../state/events";
import { useSessionsStore } from "../../../state/sessions";
import { useTurnsStore } from "../../../state/turns";

export function useSessionData(sessionId: string): void {
  const resyncToken = useEventsStore((state) => state.resyncToken);

  useEffect(() => {
    if (!sessionId) return;
    void useSessionsStore.getState().open(sessionId);
    void useTurnsStore.getState().ensure(sessionId);
    const auth = useAuthStore.getState();
    if (auth.can("approvals:read")) void useApprovalsStore.getState().loadForSession(sessionId);
    if (auth.can("supervision:read")) void useEscalationsStore.getState().loadForSession(sessionId);
  }, [sessionId]);

  useEffect(() => {
    if (!sessionId || resyncToken === 0) return;
    void useSessionsStore.getState().open(sessionId);
    void useTurnsStore.getState().load(sessionId, true);
  }, [resyncToken, sessionId]);
}
