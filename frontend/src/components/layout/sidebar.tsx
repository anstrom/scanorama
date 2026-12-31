import { useState } from "react";
import { useRouterState } from "@tanstack/react-router";
import { cn } from "../../lib/utils";
import {
  LayoutDashboard,
  Radar,
  Server,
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

const adminNav: NavItem[] = [{ label: "Admin", href: "#/admin", icon: Shield }];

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
  return (
    <a
      href={item.href}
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
      if (active && routePath === "/services") {
        return (
          <div key={item.href}>
            <NavLink item={item} collapsed={collapsed} active={currentPath === routePath} />
            <div role="group" aria-label="Service reports"
              className={cn("space-y-0.5", !collapsed && "ml-4 border-l border-border pl-2")}>
              {renderNavItems(reports)}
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
      <nav className="flex-1 py-2 px-2 space-y-0.5 overflow-y-auto">
        {renderNavItems(mainNav)}
      </nav>

      {/* Divider + admin nav */}
      <div className="px-2 pb-2 space-y-0.5">
        <div className="border-t border-border my-1" />
        {renderNavItems(adminNav)}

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
