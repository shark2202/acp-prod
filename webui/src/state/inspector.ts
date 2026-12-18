import { create } from "zustand";

export type InspectorTab = "details" | "approvals" | "escalations" | "events" | "usage";

interface InspectorState {
  tab: InspectorTab;
  open: boolean;
  setTab: (tab: InspectorTab) => void;
  setOpen: (open: boolean) => void;
}

export const useInspectorStore = create<InspectorState>((set) => ({
  tab: "details",
  open: true,
  setTab: (tab) => set({ tab, open: true }),
  setOpen: (open) => set({ open }),
}));
