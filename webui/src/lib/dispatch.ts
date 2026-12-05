import type { EventEnvelope } from "../types";
import { useApprovalsStore } from "../stores/approvals";
import { useEscalationsStore } from "../stores/escalations";
import { useSessionsStore } from "../stores/sessions";
import { useTurnsStore } from "../stores/turns";
import { useAuthStore } from "../stores/auth";

export function dispatchEvent(event: EventEnvelope): void {
  const sessions = useSessionsStore();
  const turns = useTurnsStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();

  sessions.applyEvent(event);
  turns.applyEvent(event);
  approvals.applyEvent(event);
  escalations.applyEvent(event);
}

export function refreshAfterResync(): void {
  const auth = useAuthStore();
  if (!auth.connected) return;
  const sessions = useSessionsStore();
  const turns = useTurnsStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();

  void sessions.load(true);
  void approvals.load();
  void escalations.load();
  const currentId = sessions.current?.id;
  if (currentId) void turns.load(currentId, true);
}
