import { useEffect, useState } from "react";
import { X } from "lucide-react";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { formatBeijingTime } from "@/lib/communityTime";
import type { Announcement, CommunityNotification } from "@/api/communityTypes";
import { communityApi } from "@/api/community";
import { MarkdownView } from "./MarkdownView";

type Props = {
  notifications: CommunityNotification[];
  unreadCount: number;
  onRead: (id: string) => void;
  onReadAll: () => void;
};

// Portal notifications use dotted event names; simple names stay supported.
const TYPE_KEYS: Record<string, string> = {
  "announcement.published": "announcement",
  announcement: "announcement",
  "post.created": "post",
  post: "post",
  "follow.created": "follow",
  follow: "follow",
  "reply.created": "reply",
  reply: "reply",
  "post.liked": "like",
  like: "like",
  "ticket.reply": "ticket",
  ticket: "ticket",
  admin: "admin",
  system: "system",
};

function actorLabel(value: unknown): string {
  if (!value || typeof value !== "object") return "";
  const actor = value as { nickname?: unknown; bfid?: unknown };
  if (typeof actor.nickname === "string" && actor.nickname.trim()) return actor.nickname;
  if (typeof actor.bfid === "number") return String(actor.bfid);
  return "";
}

function notificationSummary(item: CommunityNotification, fallback: string): string {
  const payload = item.payload ?? {};
  for (const key of ["title", "message", "content", "text"]) {
    const value = payload[key];
    if (typeof value === "string" && value.trim()) return value;
  }
  for (const key of ["by", "follower", "author", "user"]) {
    const label = actorLabel(payload[key]);
    if (label) return `${fallback} · ${label}`;
  }
  if (typeof payload.followerBfid === "number") return `${fallback} · ${payload.followerBfid}`;
  return fallback;
}

export function InboxPanel({ notifications, unreadCount, onRead, onReadAll }: Props) {
  const { t } = useLocale();
  const [selected, setSelected] = useState<CommunityNotification | null>(null);
  const [announcement, setAnnouncement] = useState<Announcement | null>(null);

  useEffect(() => {
    if (!selected) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setSelected(null);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [selected]);

  // Announcement notifications only carry title/id; load the full announcement
  // (with its Markdown and images) so the popup shows the complete content.
  useEffect(() => {
    setAnnouncement(null);
    if (!selected) return;
    const announcementId = String((selected.payload ?? {}).announcementId ?? "");
    if (selected.type !== "announcement.published" || !announcementId) return;
    let alive = true;
    communityApi
      .announcements(100)
      .then((res) => {
        if (!alive) return;
        const found = (res.announcements ?? []).find((item) => item.id === announcementId) ?? null;
        setAnnouncement(found);
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [selected]);

  return (
    <div data-testid="inbox-panel">
      <div className="mb-3 flex items-center justify-between gap-3">
        <p className="text-sm text-flow-mute">
          {t("community.notifications.unreadCount")}: {unreadCount}
        </p>
        {unreadCount > 0 ? (
          <Button variant="subtle" size="sm" onClick={onReadAll} testId="notifications-mark-all">
            {t("community.notifications.markAllRead")}
          </Button>
        ) : null}
      </div>
      {notifications.length === 0 ? (
        <div className="rounded-2xl border border-black/5 bg-white/85 p-6 text-center text-sm text-flow-mute">
          {t("community.notifications.empty")}
        </div>
      ) : (
        <ul className="space-y-2">
          {notifications.map((item) => {
            const typeKey = TYPE_KEYS[item.type] ?? "other";
            const typeLabel = t(`community.notifications.types.${typeKey}`);
            const summary = notificationSummary(item, typeLabel);
            return (
              <li key={item.id}>
                <button
                  type="button"
                  data-testid={`notification-item-${item.id}`}
                  onClick={() => {
                    if (!item.read) onRead(item.id);
                    setSelected(item);
                  }}
                  className={`flex w-full items-start gap-3 rounded-2xl border p-3 text-left transition-colors ${
                    item.read
                      ? "border-black/5 bg-white/70"
                      : "border-flow-teal/25 bg-flow-teal/8 hover:bg-flow-teal/12"
                  }`}
                >
                  <span
                    className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${
                      item.read ? "bg-transparent" : "bg-red-500"
                    }`}
                  />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-flow-teal">{typeLabel}</span>
                      <span className="shrink-0 font-mono text-[10px] text-flow-mute">
                        {formatBeijingTime(item.createdAt)}
                      </span>
                    </span>
                    <span className="mt-1 line-clamp-2 block break-words text-sm text-flow-ink">
                      {summary}
                    </span>
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      )}
      {selected ? (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4"
          onClick={() => setSelected(null)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label={t(`community.notifications.types.${TYPE_KEYS[selected.type] ?? "other"}`)}
            data-testid="notification-modal"
            className="flex max-h-[88vh] w-full max-w-xl flex-col rounded-2xl bg-white shadow-2xl"
            onClick={(event) => event.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-3 border-b border-black/5 px-5 py-4">
              <div>
                <p className="text-sm font-semibold text-flow-ink">
                  {t(`community.notifications.types.${TYPE_KEYS[selected.type] ?? "other"}`)}
                </p>
                <p className="mt-1 font-mono text-[11px] text-flow-mute">
                  {formatBeijingTime(selected.createdAt)}
                </p>
              </div>
              <button
                type="button"
                aria-label="close"
                data-testid="notification-modal-close"
                onClick={() => setSelected(null)}
                className="grid h-8 w-8 place-items-center rounded-full text-flow-mute hover:bg-black/5 hover:text-flow-ink"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
              {announcement ? (
                <div data-testid="notification-full-announcement">
                  <h4 className="mb-2 break-words text-sm font-semibold text-flow-ink">{announcement.title}</h4>
                  <MarkdownView source={announcement.contentMarkdown} />
                </div>
              ) : (
                <p className="whitespace-pre-wrap break-words text-sm text-flow-ink">
                  {notificationSummary(selected, t(`community.notifications.types.${TYPE_KEYS[selected.type] ?? "other"}`))}
                </p>
              )}
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
