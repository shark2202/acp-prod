import { useEffect } from "react";
import { setUnauthorizedHandler } from "../core/api";
import { useAgentsStore } from "../state/agents";
import { useApprovalsStore } from "../state/approvals";
import { useAuthStore } from "../state/auth";
import { useConnectionStore } from "../state/connection";
import { useEscalationsStore } from "../state/escalations";

export function useBootstrap(): void {
  const connected = useAuthStore((state) => state.connected);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      useConnectionStore.getState().stop();
      useAuthStore.getState().handleUnauthorized();
    });
    void useAuthStore.getState().restore();
    return () => setUnauthorizedHandler(null);
  }, []);

  useEffect(() => {
    if (!connected) {
      useConnectionStore.getState().stop();
      return;
    }
    useConnectionStore.getState().start();
    void useApprovalsStore.getState().load("pending");
    void useEscalationsStore.getState().load("open");
    void useAgentsStore.getState().load();
  }, [connected]);
}
