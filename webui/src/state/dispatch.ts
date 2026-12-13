import type { EventEnvelope } from "../core/types";
import { useAgentsStore } from "./agents";
import { useApprovalsStore } from "./approvals";
import { useAuthStore } from "./auth";
import { useEscalationsStore } from "./escalations";
import { useEventsStore } from "./events";
import { useSessionsStore } from "./sessions";
import { useTurnsStore } from "./turns";

type EventHandler = (event: EventEnvelope) => void;
type ResyncHandler = () => void | Promise<void>;

let onEvent: EventHandler = () => undefined;
let onResync: ResyncHandler = () => undefined;

export function setEventDispatcher(handler: EventHandler): void {
  onEvent = handler;
}

export function setResyncHandler(handler: ResyncHandler): void {
  onResync = handler;
}

export function dispatchEvent(event: EventEnvelope): void {
  onEvent(event);
}

export async function refreshAfterResync(): Promise<void> {
  await onResync();
  const auth = useAuthStore.getState();
  if (!auth.connected) return;
  const sessionId = useSessionsStore.getState().current?.id;
  const failed = Boolean(
    useSessionsStore.getState().error ||
      useApprovalsStore.getState().error ||
      useEscalationsStore.getState().error ||
      useAgentsStore.getState().error ||
      (sessionId ? useTurnsStore.getState().state(sessionId).error : null),
  );
  if (!failed) useEventsStore.getState().clearResync();
}

setEventDispatcher((event) => {
  useSessionsStore.getState().applyEvent(event);
  useTurnsStore.getState().applyEvent(event);
  useApprovalsStore.getState().applyEvent(event);
  useEscalationsStore.getState().applyEvent(event);
});

setResyncHandler(async () => {
  const auth = useAuthStore.getState();
  if (!auth.connected) return;
  const currentId = useSessionsStore.getState().current?.id;
  await Promise.all([
    useSessionsStore.getState().load(true),
    useApprovalsStore.getState().load(),
    useEscalationsStore.getState().load(),
    useAgentsStore.getState().load(true),
    currentId ? useTurnsStore.getState().load(currentId, true) : Promise.resolve(),
  ]);
});
