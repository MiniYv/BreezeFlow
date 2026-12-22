import { useEffect, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { MessagesSquare } from "lucide-react";
import { communityApi } from "@/api/community";
import { useLocale } from "@/i18n";

type Props = {
  collapsed?: boolean;
  onNavigate?: () => void;
};

// Thin sidebar entry. Mounted unconditionally by the shell; it renders nothing
// while the portal is disabled, still loading, or unreachable.
export function CommunityNavItem({ collapsed = false, onNavigate }: Props) {
  const { t } = useLocale();
  const { pathname } = useLocation();
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    let alive = true;
    communityApi
      .config()
      .then((cfg) => {
        if (alive) setVisible(cfg.enabled && (cfg.communityEnabled || cfg.ticketsEnabled));
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  if (!visible) return null;
  const active = pathname === "/community" || pathname.startsWith("/community/");
  return (
    <Link
      to="/community"
      onClick={onNavigate}
      data-testid="nav-community"
      className={`flex min-h-11 items-center gap-3 rounded-xl px-3 py-2 text-sm transition-colors ${
        collapsed ? "justify-center px-2" : ""
      } ${active ? "bg-flow-teal/12 font-medium text-flow-teal" : "text-flow-ink/75 hover:bg-black/5"}`}
    >
      <MessagesSquare className="h-4 w-4 shrink-0" />
      {!collapsed && t("community.nav.title")}
    </Link>
  );
}
