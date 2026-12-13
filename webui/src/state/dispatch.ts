import type { EventEnvelope } from "../core/types";
import { useAgentsStore } from "./agents";
import { useApprovalsStore } from "./approvals";
import { useAuthStore } from "./auth";
import { useEscalationsStore } from "./escalations";
import { useSessionsStore } from "./sessions";
import { useTurnsStore } from "./turns";

type EventHandler = (event: EventEnvelope) => void;

let onEvent: EventHandler = () => undefined;
let onResync: () => void = () => undefined;

export function setEventDispatcher(handler: EventHandler): void {
  onEvent = handler;
}

export function setResyncHandler(handler: () => void): void {
  onResync = handler;
}

export function dispatchEvent(event: EventEnvelope): void {
  onEvent(event);
}

export function refreshAfterResync(): void {
  onResync();
}

setEventDispatcher((event) => {
  useSessionsStore.getState().applyEvent(event);
  useTurnsStore.getState().applyEvent(event);
  useApprovalsStore.getState().applyEvent(event);
  useEscalationsStore.getState().applyEvent(event);
});

setResyncHandler(() => {
  const auth = useAuthStore.getState();
  if (!auth.connected) return;
  void useSessionsStore.getState().load(true);
  void useApprovalsStore.getState().load();
  void useEscalationsStore.getState().load();
  void useAgentsStore.getState().load(true);
  const currentId = useSessionsStore.getState().current?.id;
  if (currentId) void useTurnsStore.getState().load(currentId, true);
});
