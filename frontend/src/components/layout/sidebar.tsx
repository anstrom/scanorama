import { useState } from "react";
import { useNavigate, useRouterState } from "@tanstack/react-router";
import { cn } from "../../lib/utils";
import {
  LayoutDashboard,
  Radar,
  Server,
  Settings,
  Network,
  SlidersHorizontal,
  Shield,
  ShieldOff,
  Layers,
  Database,
  Package,
  Boxes,
  Globe,
  Terminal,
  FileBadge,
  PanelLeftClose,
  PanelLeftOpen,
  LogOut,
} from "lucide-react";
import { ADMIN_SECTIONS, useAdminAccess } from "../../lib/admin-sections";
import { useAuth } from "../../lib/auth";
import { signOut } from "../../api/session";
import { useToast } from "../toast-provider";

interface NavItem {
  label: string;
  href: string;
  icon: React.ElementType;
}

const reports: NavItem[] = [
  { label: "Web servers", href: "#/services/web", icon: Globe },
  { label: "SSH", href: "#/services/ssh", icon: Terminal },
  { label: "Certificates", href: "#/services/certificates", icon: FileBadge },
];

const mainNav: NavItem[] = [
  { label: "Home", href: "#/", icon: LayoutDashboard },
  { label: "Scans", href: "#/scans", icon: Radar },
  { label: "Hosts", href: "#/hosts", icon: Server },
  { label: "Services", href: "#/services", icon: Boxes },
  { label: "Networks", href: "#/networks", icon: Network },
  { label: "Exclusions", href: "#/exclusions", icon: ShieldOff },
  { label: "Groups", href: "#/groups", icon: Layers },
  { label: "Profiles", href: "#/profiles", icon: SlidersHorizontal },
  { label: "Port Database", href: "#/ports", icon: Database },
  { label: "Products", href: "#/products", icon: Package },
];

const systemNav: NavItem[] = [
  { label: "Settings", href: "#/settings", icon: Settings },
  { label: "Admin", href: "#/admin", icon: Shield },
];

function NavLink({
  item,
  collapsed,
  active,
}: {
  item: NavItem;
  collapsed: boolean;
  active: boolean;
}) {
  const Icon = item.icon;
  const navigate = useNavigate();

  // Through the router, so that LeaveGuard can hold back the click. Clicks that
  // open a new tab or window are left to the browser.
  function handleClick(event: React.MouseEvent) {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    void navigate({ to: item.href.replace(/^#/, "") as "/" });
  }

  return (
    <a
      href={item.href}
      onClick={handleClick}
      aria-label={collapsed ? item.label : undefined}
      aria-current={active ? "page" : undefined}
      title={collapsed ? item.label : undefined}
      className={cn(
        "flex items-center gap-2.5 px-2 py-1.5 rounded text-sm transition-colors",
        active
          ? "bg-nav-active text-on-nav-active font-semibold"
          : "text-text-secondary hover:text-text-primary hover:bg-surface-raised",
      )}
    >
      <Icon className="h-4 w-4 shrink-0" />
      {!collapsed && <span className="min-w-0">{item.label}</span>}
    </a>
  );
}

/** Without `collapsible` (the phone menu) it always shows its labels. */
export function Sidebar({ collapsible = true }: { collapsible?: boolean }) {
  const [collapsed, setCollapsed] = useState(false);
  // The router's location, not window.location.hash: in-app navigation
  // (navigate(), links) updates the URL with history.pushState, which fires
  // no hashchange event, so a hash listener left the old page highlighted.
  const currentPath = useRouterState({ select: (st) => st.location.pathname });
  const { signedIn, signingOut } = useAuth();
  const adminAccess = useAdminAccess();
  // The pages listed below an item while one of them, or the item itself, is open.
  const subNav: Record<string, { label: string; items: NavItem[] }> = {
    "/services": { label: "Service reports", items: reports },
    "/admin": {
      label: "Admin sections",
      // Admin itself opens Status.
      items: ADMIN_SECTIONS.filter((s) => s.id !== "status" && adminAccess[s.id] === "allowed").map(
        ({ label, path, icon }) => ({ label, href: `#${path}`, icon }),
      ),
    },
  };
  const { toast } = useToast();

  async function handleSignOut() {
    const result = await signOut();
    if (result && !result.ok) toast.error(result.message);
  }

  function renderNavItems(items: NavItem[]): React.ReactNode {
    return items.map((item) => {
      const routePath = item.href.replace(/^#/, "");
      const active =
        routePath === "/"
          ? currentPath === "/"
          : currentPath === routePath ||
            currentPath.startsWith(`${routePath}/`) ||
            (routePath === "/networks" &&
              (currentPath === "/discovery" || currentPath === "/schedules"));
      const sub = active ? subNav[routePath] : undefined;
      if (sub && sub.items.length > 0) {
        return (
          <div key={item.href}>
            <NavLink item={item} collapsed={collapsed} active={currentPath === routePath} />
            <div role="group" aria-label={sub.label}
              className={cn("space-y-0.5", !collapsed && "ml-4 border-l border-border pl-2")}>
              {renderNavItems(sub.items)}
            </div>
          </div>
        );
      }
      return (
        <NavLink
          key={item.href}
          item={item}
          collapsed={collapsed}
          active={active}
        />
      );
    });
  }

  return (
    <aside
      className={cn(
        "flex flex-col h-full bg-background border-r border-border transition-all duration-200",
        collapsed ? "w-14" : "w-56",
      )}
    >
      {/* Logo area */}
      <div className="flex items-center h-13 px-4 gap-2.5">
        <Radar className="h-5 w-5 text-text-primary shrink-0" />
        {!collapsed && (
          <span className="font-semibold text-[15px] font-stretch-[115%] text-text-primary truncate">
            Scanorama
          </span>
        )}
      </div>

      {/* Main navigation */}
      <nav className="flex min-h-0 flex-1 flex-col overflow-y-auto pt-2 px-2">
        <div className="space-y-0.5">{renderNavItems(mainNav)}</div>
        {/* At the bottom, but scrolling with the rest in a low window. */}
        <div className="mt-auto space-y-0.5 pt-2">
          <div className="border-t border-border my-1" />
          {renderNavItems(systemNav)}
        </div>
      </nav>

      <div className="px-2 pt-0.5 pb-2 space-y-0.5">
        {signedIn && (
          <button
            onClick={() => void handleSignOut()}
            disabled={!!signingOut}
            title="Sign out"
            className="flex items-center gap-2.5 px-2 py-1.5 rounded text-sm text-text-muted hover:text-text-secondary transition-colors w-full"
          >
            <LogOut className="h-4 w-4 shrink-0" />
            {!collapsed && <span className="truncate">Sign out</span>}
          </button>
        )}

        {collapsible && <button
          aria-label={collapsed ? "Expand" : "Collapse"}
          onClick={() => setCollapsed(!collapsed)}
          className="flex items-center gap-2.5 px-2 py-1.5 rounded text-sm text-text-muted hover:text-text-secondary transition-colors w-full"
        >
          {collapsed ? (
            <PanelLeftOpen className="h-4 w-4 shrink-0" />
          ) : (
            <>
              <PanelLeftClose className="h-4 w-4 shrink-0" />
              <span className="truncate">Collapse</span>
            </>
          )}
        </button>}
      </div>
    </aside>
  );
}
