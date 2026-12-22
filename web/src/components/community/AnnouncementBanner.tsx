import { useEffect } from "react";
import { Megaphone, Pin, X } from "lucide-react";
import { useLocale } from "@/i18n";
import { formatBeijingTime } from "@/lib/communityTime";
import type { Announcement } from "@/api/communityTypes";
import { MarkdownView } from "./MarkdownView";

type BannerProps = {
  announcements: Announcement[];
  readIds: string[];
  onOpen: (id: string) => void;
  onViewAll: () => void;
};

export function AnnouncementBanner({ announcements, readIds, onOpen, onViewAll }: BannerProps) {
  const { t } = useLocale();
  const unread = announcements.filter((item) => !readIds.includes(item.id));
  if (unread.length === 0) return null;
  const latest = unread[0];
  return (
    <div
      data-testid="announcement-banner"
      className="mb-4 flex items-start justify-between gap-3 rounded-2xl border border-flow-amber/40 bg-flow-amber/12 px-4 py-3"
    >
      <div className="flex min-w-0 items-start gap-2.5">
        <Megaphone className="mt-0.5 h-4 w-4 shrink-0 text-[#a97b24]" />
        <div className="min-w-0">
          <p className="text-[11px] font-medium uppercase tracking-wide text-[#a97b24]">
            {t("community.announcements.newBanner")}
          </p>
          <p className="truncate text-sm font-semibold text-flow-ink" title={latest.title}>
            {latest.title}
          </p>
          <p className="mt-0.5 text-[11px] text-flow-mute">
            {formatBeijingTime(latest.createdAt)}
            {unread.length > 1 ? ` · ${t("community.announcements.moreUnread")} (${unread.length - 1})` : ""}
          </p>
        </div>
      </div>
      <div className="flex shrink-0 flex-col items-end gap-1 self-center">
        <button
          type="button"
          data-testid="announcement-banner-open"
          onClick={() => onOpen(latest.id)}
          className="shrink-0 rounded-lg bg-white/80 px-3 py-1.5 text-xs font-medium text-[#8a631c] transition-colors hover:bg-white"
        >
          {t("community.announcements.view")}
        </button>
        {announcements.length > 1 ? (
          <button
            type="button"
            data-testid="announcement-banner-all"
            onClick={onViewAll}
            className="text-[11px] text-[#8a631c] underline-offset-2 hover:underline"
          >
            {t("community.announcements.viewAll")}
          </button>
        ) : null}
      </div>
    </div>
  );
}

type ListProps = {
  announcements: Announcement[];
  readIds: string[];
  onMarkRead: (id: string) => void;
  onOpen: (id: string) => void;
};

export function AnnouncementList({ announcements, readIds, onMarkRead, onOpen }: ListProps) {
  const { t } = useLocale();

  if (announcements.length === 0) {
    return (
      <div className="rounded-2xl border border-black/5 bg-white/85 p-6 text-center text-sm text-flow-mute">
        {t("community.announcements.empty")}
      </div>
    );
  }

  return (
    <div>
      <p className="mb-3 text-xs text-flow-mute" data-testid="announcement-count">
        {t("community.announcements.title")} · {announcements.length}
      </p>
      <ul className="space-y-3" data-testid="announcement-list">
        {announcements.map((item) => {
          const isUnread = !readIds.includes(item.id);
          return (
            <li
              key={item.id}
              data-testid={`announcement-${item.id}`}
              className="rounded-2xl border border-black/5 bg-white/85 p-4 shadow-sm"
            >
              <button
                type="button"
                className="flex w-full items-start justify-between gap-3 text-left"
                onClick={() => {
                  if (isUnread) onMarkRead(item.id);
                  onOpen(item.id);
                }}
              >
                <span className="flex min-w-0 items-center gap-2">
                  {isUnread ? (
                    <span
                      data-testid={`announcement-unread-${item.id}`}
                      className="h-2 w-2 shrink-0 rounded-full bg-red-500"
                    />
                  ) : null}
                  <span className="truncate text-sm font-semibold text-flow-ink">{item.title}</span>
                  {item.pinned ? (
                    <span className="inline-flex items-center gap-1 rounded-full bg-flow-amber/15 px-2 py-0.5 text-[10px] text-[#a97b24]">
                      <Pin className="h-3 w-3" />
                      {t("community.announcements.pinned")}
                    </span>
                  ) : null}
                </span>
                <span className="shrink-0 font-mono text-[11px] text-flow-mute">
                  {formatBeijingTime(item.createdAt)}
                </span>
              </button>
              {item.versionTag ? (
                <p className="mt-1 text-[11px] text-flow-mute">{item.versionTag}</p>
              ) : null}
              <p className="mt-2 line-clamp-2 break-words text-xs text-flow-mute">{item.contentMarkdown}</p>
              <button
                type="button"
                data-testid={`announcement-preview-open-${item.id}`}
                onClick={() => {
                  if (isUnread) onMarkRead(item.id);
                  onOpen(item.id);
                }}
                className="mt-2 text-[11px] text-flow-teal hover:underline"
              >
                {t("community.announcements.view")}
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

type ModalProps = {
  announcement: Announcement | null;
  onClose: () => void;
};

// Full announcement popup. The list and banner only show previews; clicking any
// announcement opens this bounded, scrollable dialog over the page.
export function AnnouncementModal({ announcement, onClose }: ModalProps) {
  const { t } = useLocale();

  useEffect(() => {
    if (!announcement) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [announcement, onClose]);

  if (!announcement) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4"
      onClick={onClose}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={announcement.title}
        data-testid="announcement-modal"
        className="flex max-h-[88vh] w-full max-w-2xl flex-col rounded-2xl bg-white shadow-2xl"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="flex items-start justify-between gap-4 border-b border-black/5 px-5 py-4">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              {announcement.pinned ? <Pin className="h-4 w-4 shrink-0 text-[#a97b24]" /> : null}
              <h3 className="break-words text-base font-semibold text-flow-ink">{announcement.title}</h3>
            </div>
            <p className="mt-1 text-[11px] text-flow-mute">
              {formatBeijingTime(announcement.createdAt)}
              {announcement.versionTag ? ` · ${announcement.versionTag}` : ""}
            </p>
          </div>
          <button
            type="button"
            data-testid="announcement-modal-close"
            onClick={onClose}
            aria-label={t("community.announcements.close")}
            className="grid h-8 w-8 shrink-0 place-items-center rounded-full text-flow-mute transition-colors hover:bg-black/5 hover:text-flow-ink"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
          <div className="break-words">
            <MarkdownView source={announcement.contentMarkdown} />
          </div>
        </div>
      </div>
    </div>
  );
}
