import { lazy, Suspense } from "react";
import { Navigate, createBrowserRouter, useLocation } from "react-router-dom";
import { AppShell } from "./AppShell";
import { useAuthStore } from "../state/auth";
import { ConnectView } from "./views/ConnectView";
import { HomeView } from "./views/HomeView";
import { NotFoundView } from "./views/NotFoundView";
import { SessionsView } from "./views/SessionsView";
import { ApprovalsView } from "./views/ApprovalsView";
import { EscalationsView } from "./views/EscalationsView";
import { AgentsView } from "./views/AgentsView";
import { EventsView } from "./views/EventsView";
import { SettingsView } from "./views/SettingsView";
import { WorkbenchView } from "../genui/WorkbenchView";
import { HandoffRedeemView } from "../genui/HandoffRedeemView";
import { McpAppHostView } from "../genui/McpAppHostView";

const SessionView = lazy(() =>
  import("./views/SessionView").then((module) => ({ default: module.SessionView })),
);

function RequireAuth({ children }: { children: React.ReactNode }) {
  const connected = useAuthStore((state) => state.connected);
  const location = useLocation();
  if (!connected) {
    return <Navigate to="/connect" replace state={{ next: location.pathname + location.search }} />;
  }
  return <>{children}</>;
}

export const routes = [
  { path: "/connect", element: <ConnectView /> },
  {
    path: "/",
    element: (
      <RequireAuth>
        <AppShell />
      </RequireAuth>
    ),
    children: [
      { index: true, element: <HomeView /> },
      { path: "sessions", element: <SessionsView /> },
      {
        path: "sessions/:id",
        element: (
          <Suspense fallback={<p>Loading…</p>}>
            <SessionView />
          </Suspense>
        ),
      },
      { path: "inbox/approvals", element: <ApprovalsView /> },
      { path: "inbox/escalations", element: <EscalationsView /> },
      { path: "agents", element: <AgentsView /> },
      { path: "events", element: <EventsView /> },
      { path: "workbench", element: <WorkbenchView /> },
      { path: "handoff/redeem", element: <HandoffRedeemView /> },
      { path: "mcp-app", element: <McpAppHostView /> },
      { path: "settings", element: <SettingsView /> },
      { path: "*", element: <NotFoundView /> },
    ],
  },
];

export const router = createBrowserRouter(routes);
