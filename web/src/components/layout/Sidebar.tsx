import { useEffect, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { Activity, FileText, LayoutDashboard, PanelLeftClose, PanelLeftOpen, Settings, ShieldCheck, Terminal, Users } from "lucide-react";
import { api } from "@/api/client";
import { CommunityNavItem } from "@/components/community/CommunityNavItem";
import { useLocale } from "@/i18n";
import type { Locale } from "@/i18n";

const items = [
  { to: "/", key: "dashboard", icon: LayoutDashboard, label: "dashboard.title" },
  { to: "/instances", key: "instances", icon: Users, label: "instances.title" },
  { to: "/permissions", key: "permissions", icon: ShieldCheck, label: "permissions.title" },
  { to: "/logs", key: "logs", icon: FileText, label: "logs.title" },
  { to: "/actions", key: "actions", icon: Terminal, label: "actions.title" },
  { to: "/settings", key: "settings", icon: Settings, label: "settings.title" },
];

type SidebarProps = {
  mobile?: boolean;
  open?: boolean;
  onClose?: () => void;
};

export function Sidebar({ mobile = false, open = false, onClose }: SidebarProps) {
  const { pathname } = useLocation();
  const { t, locale, setLocale, messages } = useLocale();
  const [stateVersion, setStateVersion] = useState("");
  // Desktop-only collapse: hides the label text and keeps the icons. Mobile
  // keeps its own drawer behaviour and is not affected.
  const [collapsed, setCollapsed] = useState(false);

  useEffect(() => {
    void api.health().then((res) => setStateVersion(res.version)).catch(() => undefined);
  }, []);

  const panel = (
    <>
      <div className="mb-8 px-2">
        <div className={`flex items-center gap-1.5 ${collapsed ? "flex-col" : "justify-between"}`}>
          <div className="flex min-w-0 items-end gap-1.5">
            <Activity className="h-6 w-6 shrink-0 text-flow-teal" />
            {!collapsed && (
              <>
                <span className="truncate text-lg font-semibold tracking-tight">{messages.common.appName}</span>
                <span className="rounded-md bg-flow-teal/12 px-1.5 py-0.5 text-[10px] font-semibold leading-none text-flow-teal">
                  v{stateVersion}
                </span>
              </>
            )}
          </div>
          {!mobile && (
            <button
              type="button"
              onClick={() => setCollapsed((c) => !c)}
              className="shrink-0 rounded-lg p-1.5 text-flow-mute transition-colors hover:bg-black/5 hover:text-flow-ink"
              aria-label={collapsed ? messages.common.expandMenu : messages.common.collapseMenu}
              title={collapsed ? messages.common.expandMenu : messages.common.collapseMenu}
            >
              {collapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
            </button>
          )}
        </div>
        {!collapsed && <p className="mt-1 text-xs text-flow-mute">{messages.common.appTagline}</p>}
      </div>

      <nav className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto">
        {items.map((item) => {
          const active = pathname === item.to || (item.to !== "/" && pathname.startsWith(`${item.to}/`));
          const Icon = item.icon;
          return (
            <Link
              key={item.key}
              to={item.to}
              onClick={onClose}
              className={`flex min-h-11 items-center gap-3 rounded-xl px-3 py-2 text-sm transition-colors ${
                collapsed ? "justify-center px-2" : ""
              } ${
                active ? "bg-flow-teal/12 font-medium text-flow-teal" : "text-flow-ink/75 hover:bg-black/5"
              }`}
            >
              <Icon className="h-4 w-4 shrink-0" />
              {!collapsed && t(item.label)}
            </Link>
          );
        })}
        <CommunityNavItem collapsed={collapsed} onNavigate={onClose} />
      </nav>

      {!collapsed && (
        <div className="mt-6 border-t border-black/5 pt-4">
          <p className="mb-2 px-2 text-xs text-flow-mute">{messages.common.locale.label}</p>
          <div className={mobile ? "grid grid-cols-3 gap-1" : "flex flex-col gap-1"}>
            {(["zh-CN", "en-US", "ja-JP"] as Locale[]).map((code) => (
              <button
                key={code}
                onClick={() => setLocale(code)}
                className={`rounded-lg px-3 py-2 text-left text-xs transition-colors ${
                  locale === code ? "bg-flow-teal/12 text-flow-teal" : "text-flow-mute hover:bg-black/5"
                }`}
              >
                {messages.common.locale[code]}
              </button>
            ))}
          </div>
        </div>
      )}
    </>
  );

  if (mobile) {
    return (
      <aside
        id="mobile-navigation"
        role="dialog"
        aria-modal="true"
        aria-label={messages.common.navigation}
        className={`mobile-drawer ${open ? "mobile-drawer-open" : ""}`}
      >
        {panel}
      </aside>
    );
  }

  return (
    <aside
      className={`sticky top-0 hidden h-screen shrink-0 flex-col border-r border-black/5 bg-white/70 backdrop-blur lg:flex ${
        collapsed ? "w-16 px-2 py-6" : "w-64 px-4 py-6"
      }`}
    >
      {panel}
    </aside>
  );
}
