import { useState } from "react";
import { ArrowLeft, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { formatBeijingTime } from "@/lib/communityTime";
import type { CommunityUser, Post, Reply } from "@/api/communityTypes";
import { CommunityAvatar } from "./CommunityAvatar";
import { MarkdownView } from "./MarkdownView";
import { PostCard } from "./PostCard";

type Props = {
  post: Post;
  replies: Reply[];
  loading: boolean;
  currentUser: CommunityUser | null;
  onBack: () => void;
  onLike: (post: Post) => void;
  onReply: (content: string) => Promise<void>;
  onDeleteReply: (replyId: string) => Promise<void>;
  onEdit?: (post: Post) => void;
  onDelete: (post: Post) => void;
  onToggleVisibility: (post: Post) => void;
  onAuthor: (post: Post) => void;
};

export function PostDetail({
  post,
  replies,
  loading,
  currentUser,
  onBack,
  onLike,
  onReply,
  onDeleteReply,
  onEdit,
  onDelete,
  onToggleVisibility,
  onAuthor,
}: Props) {
  const { t } = useLocale();
  const [replyText, setReplyText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submitReply = async () => {
    setError("");
    if (!replyText.trim()) return;
    setBusy(true);
    try {
      await onReply(replyText.trim());
      setReplyText("");
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.replies.failed"));
    } finally {
      setBusy(false);
    }
  };

  const removeReply = async (reply: Reply) => {
    if (!window.confirm(t("community.replies.deleteConfirm"))) return;
    setError("");
    try {
      await onDeleteReply(reply.id);
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.replies.failed"));
    }
  };

  return (
    <div data-testid="post-detail" className="space-y-4">
      <button
        type="button"
        data-testid="post-detail-back"
        onClick={onBack}
        className="inline-flex items-center gap-1.5 text-sm text-flow-mute hover:text-flow-ink"
      >
        <ArrowLeft className="h-4 w-4" />
        {t("community.posts.back")}
      </button>

      <PostCard
        post={post}
        currentUserId={currentUser?.userId}
        showOpen={false}
        onLike={onLike}
        onEdit={onEdit}
        onDelete={onDelete}
        onToggleVisibility={onToggleVisibility}
        onAuthor={onAuthor}
      />

      <section className="rounded-2xl border border-black/5 bg-white/90 p-4 shadow-sm">
        <h3 className="mb-3 text-sm font-semibold text-flow-ink">{t("community.replies.title")}</h3>
        {loading ? (
          <p className="text-xs text-flow-mute">{t("community.status.loading")}</p>
        ) : replies.length === 0 ? (
          <p data-testid="no-replies" className="text-xs text-flow-mute">
            {t("community.replies.empty")}
          </p>
        ) : (
          <ul data-testid="post-replies" className="space-y-3">
            {replies.map((reply) => {
              const canDelete = Boolean(
                currentUser &&
                  (reply.author?.userId === currentUser.userId || currentUser.role === "admin"),
              );
              return (
                <li
                  key={reply.id}
                  data-testid={`reply-${reply.id}`}
                  className="rounded-xl bg-black/[0.02] p-3"
                >
                  <div className="flex items-start gap-2.5">
                    <CommunityAvatar url={reply.author?.avatarUrl} name={reply.author?.nickname ?? ""} size={30} />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="flex items-center gap-1.5 text-xs">
                          <span className="font-medium text-flow-ink">{reply.author?.nickname}</span>
                          <span className="font-mono text-[10px] text-flow-mute">
                            {t("community.profile.bfid")} {reply.author?.bfid}
                          </span>
                        </span>
                        <span className="flex items-center gap-2">
                          <span className="font-mono text-[10px] text-flow-mute">
                            {formatBeijingTime(reply.createdAt)}
                          </span>
                          {canDelete ? (
                            <button
                              type="button"
                              data-testid={`reply-delete-${reply.id}`}
                              aria-label={t("community.replies.delete")}
                              title={t("community.replies.delete")}
                              onClick={() => void removeReply(reply)}
                              className="text-flow-clay hover:text-red-600"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          ) : null}
                        </span>
                      </div>
                      <div className="mt-1">
                        <MarkdownView source={reply.content} />
                      </div>
                    </div>
                  </div>
                </li>
              );
            })}
          </ul>
        )}

        {currentUser ? (
          <div className="mt-4 border-t border-black/5 pt-3">
            <label htmlFor="post-reply-input" className="mb-1 block text-xs text-flow-mute">
              {t("community.replies.placeholder")}
            </label>
            <textarea
              id="post-reply-input"
              data-testid="reply-input"
              className="min-h-[72px] w-full resize-y rounded-xl border border-black/10 bg-white px-3 py-2 text-sm text-flow-ink outline-none focus:border-flow-teal focus:ring-2 focus:ring-flow-teal/20"
              placeholder={t("community.replies.placeholder")}
              value={replyText}
              onChange={(event) => setReplyText(event.target.value)}
            />
            <div className="mt-2 flex items-center justify-between gap-2">
              <span className="text-[11px] text-flow-mute">{t("community.replies.linkHint")}</span>
              <Button size="sm" disabled={busy || !replyText.trim()} onClick={() => void submitReply()} testId="reply-submit">
                {t("community.replies.submit")}
              </Button>
            </div>
            {error ? (
              <p role="alert" className="mt-2 text-xs text-flow-clay">
                {error}
              </p>
            ) : null}
          </div>
        ) : null}
      </section>
    </div>
  );
}
