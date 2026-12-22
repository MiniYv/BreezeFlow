import { useState } from "react";
import { Eye, EyeOff, Pin, Pencil, Reply as ReplyIcon, ThumbsUp, Trash2 } from "lucide-react";
import { useLocale } from "@/i18n";
import { formatBeijingTime } from "@/lib/communityTime";
import { isSafeImageUrl } from "@/lib/communityMedia";
import type { Post } from "@/api/communityTypes";
import { CommunityAvatar } from "./CommunityAvatar";
import { MarkdownView } from "./MarkdownView";

type Props = {
  post: Post;
  currentUserId?: string;
  showOpen?: boolean;
  onOpen?: (post: Post) => void;
  onEdit?: (post: Post) => void;
  onDelete?: (post: Post) => void;
  onToggleVisibility?: (post: Post) => void;
  onLike?: (post: Post) => void;
  onAuthor?: (post: Post) => void;
};

export function PostCard({
  post,
  currentUserId,
  showOpen = true,
  onOpen,
  onEdit,
  onDelete,
  onToggleVisibility,
  onLike,
  onAuthor,
}: Props) {
  const { t } = useLocale();
  const [zoomed, setZoomed] = useState<string | null>(null);
  const isAuthor = Boolean(currentUserId && post.author?.userId === currentUserId);
  const images = (post.images ?? []).filter((image) => image && isSafeImageUrl(image.url));
  const isPrivate = post.visibility === "private";
  const authorName = post.author?.nickname || "";
  const longContent = (post.contentMarkdown?.length ?? 0) > 260 || (post.contentMarkdown?.split("\n").length ?? 0) > 4;

  return (
    <article
      data-testid={`post-card-${post.id}`}
      className="rounded-2xl border border-black/5 bg-white/90 p-4 shadow-sm"
    >
      <header className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <button
            type="button"
            data-testid={`post-author-${post.id}`}
            className="flex min-w-0 items-center gap-2.5 text-left"
            onClick={() => onAuthor?.(post)}
          >
            <CommunityAvatar url={post.author?.avatarUrl} name={authorName} size={36} />
            <span className="min-w-0">
              <span className="flex items-center gap-1.5">
                <span className="truncate text-sm font-medium text-flow-ink">{authorName}</span>
                {post.author?.accountType === "guest" ? (
                  <span className="rounded-full bg-flow-amber/15 px-1.5 py-0.5 text-[10px] text-[#a97b24]">
                    {t("community.auth.guestBadge")}
                  </span>
                ) : null}
              </span>
              <span className="block font-mono text-[11px] text-flow-mute">
                {t("community.profile.bfid")} {post.author?.bfid}
              </span>
            </span>
          </button>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-1">
          <span className="font-mono text-[11px] text-flow-mute">{formatBeijingTime(post.createdAt)}</span>
          <div className="flex flex-wrap justify-end gap-1">
            {post.pinned ? (
              <span className="inline-flex items-center gap-1 rounded-full bg-flow-amber/15 px-2 py-0.5 text-[10px] text-[#a97b24]">
                <Pin className="h-3 w-3" />
                {t("community.posts.pinned")}
              </span>
            ) : null}
            {isPrivate ? (
              <span
                data-testid={`post-private-${post.id}`}
                className="inline-flex items-center gap-1 rounded-full bg-black/5 px-2 py-0.5 text-[10px] text-flow-mute"
              >
                <EyeOff className="h-3 w-3" />
                {t("community.posts.privateBadge")}
              </span>
            ) : null}
            {post.editedAt ? (
              <span className="rounded-full bg-black/5 px-2 py-0.5 text-[10px] text-flow-mute">
                {t("community.posts.edited")}
              </span>
            ) : null}
          </div>
        </div>
      </header>

      <div className="mt-3">
        <button
          type="button"
          data-testid={`post-title-${post.id}`}
          onClick={() => onOpen?.(post)}
          className="text-left text-base font-semibold text-flow-ink hover:text-flow-teal"
        >
          {post.title}
        </button>
        <div className={`relative mt-1.5 ${longContent ? "max-h-40 overflow-hidden" : ""}`}>
          <MarkdownView source={post.contentMarkdown} />
          {longContent ? (
            <div className="pointer-events-none absolute inset-x-0 bottom-0 h-12 bg-gradient-to-t from-white to-transparent" />
          ) : null}
        </div>
      </div>

      {images.length > 0 ? (
        <div className="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-4">
          {images.map((image) => (
            <button
              key={image.id}
              type="button"
              onClick={() => setZoomed(image.url)}
              className="overflow-hidden rounded-xl border border-black/5"
            >
              <img
                src={image.url}
                alt={t("community.posts.imageAlt")}
                loading="lazy"
                className="h-28 w-full object-cover transition-transform hover:scale-105"
              />
            </button>
          ))}
        </div>
      ) : null}

      <footer className="mt-3 flex flex-wrap items-center gap-1.5 border-t border-black/5 pt-2.5">
        {onLike ? (
          <button
            type="button"
            data-testid={`post-like-${post.id}`}
            aria-pressed={post.likedByMe}
            onClick={() => onLike(post)}
            className={`inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs transition-colors ${
              post.likedByMe ? "bg-flow-teal/12 text-flow-teal" : "text-flow-mute hover:bg-black/5"
            }`}
          >
            <ThumbsUp className="h-3.5 w-3.5" />
            {post.likedByMe ? t("community.posts.unlike") : t("community.posts.like")} {post.likeCount}
          </button>
        ) : (
          <span className="inline-flex items-center gap-1 px-2 py-1 text-xs text-flow-mute">
            <ThumbsUp className="h-3.5 w-3.5" />
            {post.likeCount}
          </span>
        )}
        <button
          type="button"
          data-testid={`post-replies-${post.id}`}
          onClick={() => onOpen?.(post)}
          className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs text-flow-mute transition-colors hover:bg-black/5"
        >
          <ReplyIcon className="h-3.5 w-3.5" />
          {t("community.posts.replies")} {post.replyCount}
        </button>
        {showOpen && onOpen ? (
          <button
            type="button"
            onClick={() => onOpen(post)}
            data-testid={`post-view-${post.id}`}
            className="ml-auto rounded-lg px-2 py-1 text-xs text-flow-teal hover:bg-flow-teal/10"
          >
            {t("community.posts.view")}
          </button>
        ) : null}
        {isAuthor ? (
          <span className="ml-auto flex items-center gap-1">
            {onToggleVisibility ? (
              <button
                type="button"
                data-testid={`post-visibility-${post.id}`}
                onClick={() => onToggleVisibility(post)}
                className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs text-flow-mute transition-colors hover:bg-black/5"
              >
                {isPrivate ? <Eye className="h-3.5 w-3.5" /> : <EyeOff className="h-3.5 w-3.5" />}
                {isPrivate ? t("community.posts.makePublic") : t("community.posts.makePrivate")}
              </button>
            ) : null}
            {onEdit ? (
              <button
                type="button"
                data-testid={`post-edit-${post.id}`}
                onClick={() => onEdit(post)}
                className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs text-flow-mute transition-colors hover:bg-black/5"
              >
                <Pencil className="h-3.5 w-3.5" />
                {t("community.posts.edit")}
              </button>
            ) : null}
            {onDelete ? (
              <button
                type="button"
                data-testid={`post-delete-${post.id}`}
                onClick={() => onDelete(post)}
                className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs text-flow-clay transition-colors hover:bg-flow-clay/10"
              >
                <Trash2 className="h-3.5 w-3.5" />
                {t("community.posts.delete")}
              </button>
            ) : null}
          </span>
        ) : null}
      </footer>

      {zoomed ? (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 grid place-items-center bg-black/70 p-6"
          onClick={() => setZoomed(null)}
        >
          <button
            type="button"
            aria-label={t("common.close")}
            className="absolute right-5 top-5 rounded-lg bg-white/90 px-3 py-1.5 text-sm text-flow-ink"
            onClick={() => setZoomed(null)}
          >
            {t("common.close")}
          </button>
          <img src={zoomed} alt={t("community.posts.imageAlt")} className="max-h-full max-w-full rounded-xl" />
        </div>
      ) : null}
    </article>
  );
}
