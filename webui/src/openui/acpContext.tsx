import { createContext, useContext, type ReactNode } from "react";

export interface AcpUiActions {
  decideApproval: (id: string, decision: "approve" | "deny") => Promise<void>;
  replyEscalation: (id: string, text: string) => Promise<void>;
  openSession: (id: string) => void;
  openInspector: (tab: "details" | "approvals" | "escalations" | "events" | "usage") => void;
  sendMessage: (text: string) => void;
  toast: (message: string, tone?: "info" | "success" | "warning" | "danger", detail?: string) => void;
}

const AcpUiContext = createContext<AcpUiActions | null>(null);

export function AcpUiProvider({ actions, children }: { actions: AcpUiActions; children: ReactNode }) {
  return <AcpUiContext.Provider value={actions}>{children}</AcpUiContext.Provider>;
}

export function useAcpUi(): AcpUiActions {
  const value = useContext(AcpUiContext);
  if (!value) throw new Error("AcpUiProvider is missing");
  return value;
}
