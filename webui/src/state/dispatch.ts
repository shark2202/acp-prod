import type { EventEnvelope } from "../core/types";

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
