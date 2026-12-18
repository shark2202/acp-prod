import { NavLink, Outlet } from "react-router-dom";
import { useI18nValue } from "./Providers";
import { SessionList } from "./features/sessions/SessionList";
import { useApprovalsStore } from "../state/approvals";
import { useAuthStore } from "../state/auth";
import { useConnectionStore } from "../state/connection";
import { useEscalationsStore } from "../state/escalations";
import { useUiStore } from "../state/ui";

const linkClass = ({ isActive }: { isActive: boolean }) => (isActive ? "acp-nav-item active" : "acp-nav-item");

export function AppShell() {
  const { t } = useI18nValue();
  const auth = useAuthStore();
  const connection = useConnectionStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const ui = useUiStore();
  const pendingApprovals = approvals.items.filter((item) => item.status === "pending").length;
  const openEscalations = escalations.openCount();

  return (
    <div className={`acp-shell${ui.sidebarOpen ? " sidebar-open" : ""}`}>
      <a className="acp-skip" href="#acp-main">Skip to content</a>
      <aside className="acp-sidebar" aria-label="Main navigation">
        <div className="acp-brand">
          <span className="acp-brand-mark">A</span>
          <div>
            <strong>ACP Prod</strong>
            <small>WebUI</small>
          </div>
        </div>
        <nav className="acp-nav">
          <NavLink to="/" end className={linkClass} data-testid="nav-overview">{t("nav.overview")}</NavLink>
          <NavLink to="/sessions" className={linkClass} data-testid="nav-sessions">{t("nav.sessions")}</NavLink>
          <NavLink to="/inbox/approvals" className={linkClass} data-testid="nav-approvals">
            {t("nav.approvals")} {pendingApprovals > 0 ? <span className="acp-badge">{pendingApprovals}</span> : null}
          </NavLink>
          <NavLink to="/inbox/escalations" className={linkClass} data-testid="nav-escalations">
            {t("nav.escalations")} {openEscalations > 0 ? <span className="acp-badge">{openEscalations}</span> : null}
          </NavLink>
          <div className="acp-nav-sep" />
          <NavLink to="/agents" className={linkClass} data-testid="nav-agents">{t("nav.agents")}</NavLink>
          <NavLink to="/events" className={linkClass} data-testid="nav-events">{t("nav.events")}</NavLink>
          <NavLink to="/workbench" className={linkClass} data-testid="nav-workbench">{t("nav.workbench")}</NavLink>
          <NavLink to="/handoff/redeem" className={linkClass} data-testid="nav-handoff">{t("nav.handoff")}</NavLink>
          <NavLink to="/mcp-app" className={linkClass} data-testid="nav-mcp-app">{t("nav.mcpApp")}</NavLink>
          <NavLink to="/settings" className={linkClass} data-testid="nav-settings">{t("nav.settings")}</NavLink>
        </nav>
        <div className="acp-nav-sep" />
        <SessionList />
        <div className="acp-sidebar-foot">
          <span className="acp-mono">{auth.workspace}/{auth.environment}</span>
        </div>
      </aside>
      <button className="acp-backdrop" type="button" aria-label="Close navigation" onClick={() => ui.toggleSidebar(false)} />
      <div className="acp-main">
        <header className="acp-topbar">
          <button className="acp-icon-btn" type="button" aria-label="Open navigation" onClick={() => ui.toggleSidebar()}>☰</button>
          <span className="acp-connection" data-state={connection.state}>{t(connection.statusText())}</span>
          <span className="acp-mono">{auth.workspace}/{auth.environment}</span>
          <button className="acp-button" type="button" onClick={() => auth.logout()}>{t("common.logout")}</button>
        </header>
        <main id="acp-main" className="acp-content">
          <Outlet />
        </main>
      </div>
      <div className="acp-toasts" aria-live="polite">
        {ui.toasts.map((toast) => (
          <div key={toast.id} className="acp-toast" data-tone={toast.tone}>
            <strong>{toast.message}</strong>
            {toast.detail ? <p>{toast.detail}</p> : null}
            <button type="button" aria-label="Dismiss" onClick={() => ui.dismiss(toast.id)}>×</button>
          </div>
        ))}
      </div>
    </div>
  );
}
