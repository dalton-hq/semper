import type { ReactNode } from "react";
import { useShell } from "../lib/shell";
import { SidebarGlyph } from "./Icons";

/** The bar at the top of every view, with the button that brings the sidebar back. */
export function Topbar({ children, actions }: { children: ReactNode; actions?: ReactNode }) {
  const { showSidebar, drawerOpen } = useShell();
  return (
    <header className="topbar">
      <button type="button" className="icon-button sidebar-open" aria-label="Show agents" aria-expanded={drawerOpen} onClick={showSidebar}>
        <SidebarGlyph />
      </button>
      <div className="topbar-title">{children}</div>
      {actions ? <div className="topbar-actions">{actions}</div> : null}
    </header>
  );
}
