import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { MessageCircle } from "lucide-react";
import { communityApi } from "@/api/community";
import { readSession } from "@/lib/communityCache";
import { useLocale } from "@/i18n";

export function formatUnreadCount(count: number): string {
  if (!Number.isFinite(count) || count <= 0) return "";
  if (count > 99) return "99+";
  return String(Math.floor(count));
}

// Dashboard bubble. Every failure path is silent: disabled config, missing
// session or a failing API simply keeps the dashboard untouched.
export function NotificationBell() {
  const { t } = useLocale();
  const navigate = useNavigate();
  const [enabled, setEnabled] = useState(false);
  const [hasSession, setHasSession] = useState(() => Boolean(readSession()));
  const [unread, setUnread] = useState(0);

  useEffect(() => {
    let alive = true;
    communityApi
      .config()
      .then((cfg) => {
        if (alive) setEnabled(cfg.enabled && cfg.communityEnabled);
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  const load = useCallback(() => {
    if (!readSession()) {
      setHasSession(false);
      setUnread(0);
      return;
    }
    setHasSession(true);
    communityApi
      .notifications(20)
      .then((res) => setUnread(Number(res.unreadCount) || 0))
      .catch(() => undefined);
  }, []);

  useEffect(() => {
    if (!enabled) return;
    load();
    const timer = window.setInterval(load, 30000);
    const refresh = () => load();
    window.addEventListener("focus", refresh);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", refresh);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [enabled, load]);

  if (!enabled || !hasSession) return null;
  const label = formatUnreadCount(unread);
  return (
    <button
      type="button"
      data-testid="community-notification-bell"
      aria-label={t("community.notifications.bellLabel")}
      title={t("community.notifications.bellLabel")}
      onClick={() => navigate("/community?tab=messages")}
      className="relative grid h-9 w-9 place-items-center rounded-xl border border-black/10 bg-white text-flow-ink transition-colors hover:bg-black/5"
    >
      <MessageCircle className="h-4 w-4" />
      {label ? (
        <span
          data-testid="community-unread-badge"
          className="absolute -right-1.5 -top-1.5 inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-red-500 px-1 text-[10px] font-semibold leading-none text-white"
        >
          {label}
        </span>
      ) : null}
    </button>
  );
}
