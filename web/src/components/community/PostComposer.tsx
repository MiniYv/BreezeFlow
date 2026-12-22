import { useEffect, useRef, useState } from "react";
import { Bold, Code, Heading2, ImagePlus, Italic, Link2, X } from "lucide-react";
import { communityApi } from "@/api/community";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { clearDraft, readDraft, userCacheKey, writeDraft } from "@/lib/communityCache";
import {
  ALLOWED_IMAGE_TYPES,
  MAX_POST_IMAGES,
  MAX_POST_IMAGE_BYTES,
  validateImageFile,
} from "@/lib/communityMedia";
import type { Channel, CommunityUser, Post, PostImage, Visibility } from "@/api/communityTypes";

export type ComposerInput = {
  channelId: string;
  title: string;
  contentMarkdown: string;
  imageIds: string[];
  visibility: Visibility;
};

type Props = {
  channels: Channel[];
  currentUser: CommunityUser;
  initial?: Post | null;
  defaultChannelId?: string;
  onCancel: () => void;
  onSubmit: (input: ComposerInput) => Promise<void>;
};

const INPUT_CLASS =
  "w-full rounded-xl border border-black/10 bg-white px-3 py-2 text-sm text-flow-ink outline-none focus:border-flow-teal focus:ring-2 focus:ring-flow-teal/20";

export function PostComposer({ channels, currentUser, initial, defaultChannelId, onCancel, onSubmit }: Props) {
  const { t } = useLocale();
  const userKey = userCacheKey(currentUser);
  const draftId = initial ? `edit-${initial.id}` : "new";
  const [draft] = useState(() => (initial ? null : readDraft(userKey, draftId)));

  const pickChannel = (): string => {
    if (initial) return initial.channelId;
    if (draft?.channelId && channels.some((channel) => channel.id === draft.channelId)) return draft.channelId;
    if (defaultChannelId && channels.some((channel) => channel.id === defaultChannelId)) return defaultChannelId;
    const writable = channels.find((channel) => channel.postingEnabled);
    return (writable ?? channels[0])?.id ?? "";
  };

  const [channelId, setChannelId] = useState(pickChannel);
  const [title, setTitle] = useState(initial?.title ?? draft?.title ?? "");
  const [content, setContent] = useState(initial?.contentMarkdown ?? draft?.contentMarkdown ?? "");
  const [visibility, setVisibility] = useState<Visibility>(initial?.visibility ?? draft?.visibility ?? "public");
  const [images, setImages] = useState<PostImage[]>(initial?.images ?? []);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [uploading, setUploading] = useState(false);
  const contentRef = useRef<HTMLTextAreaElement | null>(null);

  useEffect(() => {
    if (initial || !userKey) return;
    writeDraft(userKey, draftId, { channelId, title, contentMarkdown: content, visibility });
  }, [initial, userKey, draftId, channelId, title, content, visibility]);

  const currentChannel = channels.find((channel) => channel.id === channelId);
  const readonly = Boolean(currentChannel && !currentChannel.postingEnabled && !initial);

  const wrapSelection = (before: string, after: string, placeholder: string) => {
    const element = contentRef.current;
    const start = element?.selectionStart ?? content.length;
    const end = element?.selectionEnd ?? content.length;
    const selected = content.slice(start, end) || placeholder;
    const next = `${content.slice(0, start)}${before}${selected}${after}${content.slice(end)}`;
    setContent(next);
  };

  const insertLink = () => {
    const label = t("community.posts.linkText");
    const url = t("community.posts.linkUrl");
    const element = contentRef.current;
    const start = element?.selectionStart ?? content.length;
    const end = element?.selectionEnd ?? content.length;
    const selected = content.slice(start, end) || label;
    const next = `${content.slice(0, start)}[${selected}](${url})${content.slice(end)}`;
    setContent(next);
  };

  const handleFiles = async (fileList: FileList | null) => {
    setError("");
    if (!fileList || fileList.length === 0) return;
    const files = Array.from(fileList);
    if (images.length + files.length > MAX_POST_IMAGES) {
      setError(t("community.posts.imageLimit"));
      return;
    }
    for (const file of files) {
      const reason = validateImageFile(file, MAX_POST_IMAGE_BYTES);
      if (reason === "type") {
        setError(t("community.posts.imageType"));
        return;
      }
      if (reason === "size") {
        setError(t("community.posts.imageSize"));
        return;
      }
    }
    setUploading(true);
    try {
      for (const file of files) {
        const uploaded = await communityApi.uploadMedia(file);
        setImages((prev) => [...prev, { id: uploaded.id, url: uploaded.url }]);
      }
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.posts.uploadFailed"));
    } finally {
      setUploading(false);
    }
  };

  const submit = async () => {
    setError("");
    if (readonly) {
      setError(t("community.posts.readonlyHint"));
      return;
    }
    if (!title.trim()) {
      setError(t("community.posts.titleRequired"));
      return;
    }
    if (!content.trim()) {
      setError(t("community.posts.contentRequired"));
      return;
    }
    if (!channelId) return;
    setBusy(true);
    try {
      await onSubmit({
        channelId,
        title: title.trim(),
        contentMarkdown: content,
        imageIds: images.map((image) => image.id),
        visibility,
      });
      clearDraft(userKey, draftId);
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.posts.submitFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section
      data-testid="composer"
      className="rounded-2xl border border-black/5 bg-white/95 p-4 shadow-sm"
    >
      <h3 className="mb-3 text-sm font-semibold text-flow-ink">
        {initial ? t("community.posts.editPost") : t("community.posts.newPost")}
      </h3>
      <div className="grid gap-3 sm:grid-cols-2">
        <div>
          <label htmlFor="composer-channel" className="mb-1 block text-xs text-flow-mute">
            {t("community.posts.channel")}
          </label>
          <select
            id="composer-channel"
            data-testid="composer-channel"
            className={INPUT_CLASS}
            value={channelId}
            disabled={Boolean(initial)}
            onChange={(event) => setChannelId(event.target.value)}
          >
            {channels.map((channel) => (
              <option key={channel.id} value={channel.id}>
                {channel.name} ({channel.id})
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor="composer-visibility" className="mb-1 block text-xs text-flow-mute">
            {t("community.posts.visibility")}
          </label>
          <select
            id="composer-visibility"
            data-testid="composer-visibility"
            className={INPUT_CLASS}
            value={visibility}
            onChange={(event) => setVisibility(event.target.value === "private" ? "private" : "public")}
          >
            <option value="public">{t("community.posts.public")}</option>
            <option value="private">{t("community.posts.private")}</option>
          </select>
        </div>
      </div>

      <div className="mt-3">
        <label htmlFor="composer-title" className="mb-1 block text-xs text-flow-mute">
          {t("community.posts.titleLabel")}
        </label>
        <input
          id="composer-title"
          data-testid="composer-title"
          className={INPUT_CLASS}
          maxLength={120}
          placeholder={t("community.posts.titlePlaceholder")}
          value={title}
          onChange={(event) => setTitle(event.target.value)}
        />
      </div>

      <div className="mt-3">
        <label htmlFor="composer-content" className="mb-1 block text-xs text-flow-mute">
          {t("community.posts.contentLabel")}
        </label>
        <div className="mb-2 flex flex-wrap gap-1">
          <button
            type="button"
            aria-label="bold"
            title="bold"
            className="rounded-lg border border-black/10 p-1.5 text-flow-mute hover:bg-black/5"
            onClick={() => wrapSelection("**", "**", "bold")}
          >
            <Bold className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            aria-label="italic"
            title="italic"
            className="rounded-lg border border-black/10 p-1.5 text-flow-mute hover:bg-black/5"
            onClick={() => wrapSelection("*", "*", "italic")}
          >
            <Italic className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            aria-label="heading"
            title="heading"
            className="rounded-lg border border-black/10 p-1.5 text-flow-mute hover:bg-black/5"
            onClick={() => setContent((prev) => `${prev}${prev ? "\n" : ""}## `)}
          >
            <Heading2 className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            aria-label="code"
            title="code"
            className="rounded-lg border border-black/10 p-1.5 text-flow-mute hover:bg-black/5"
            onClick={() => wrapSelection("`", "`", "code")}
          >
            <Code className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            data-testid="composer-link"
            className="inline-flex items-center gap-1 rounded-lg border border-black/10 px-2 py-1.5 text-xs text-flow-mute hover:bg-black/5"
            onClick={insertLink}
          >
            <Link2 className="h-3.5 w-3.5" />
            {t("community.posts.link")}
          </button>
        </div>
        <textarea
          id="composer-content"
          data-testid="composer-content"
          ref={contentRef}
          className={`${INPUT_CLASS} min-h-[120px] resize-y font-mono`}
          placeholder={t("community.posts.contentPlaceholder")}
          value={content}
          onChange={(event) => setContent(event.target.value)}
        />
      </div>

      <div className="mt-3">
        <label className="mb-1 block text-xs text-flow-mute">{t("community.posts.images")}</label>
        <div className="flex flex-wrap gap-2">
          {images.map((image) => (
            <div key={image.id} className="relative h-20 w-20 overflow-hidden rounded-xl border border-black/5">
              <img src={image.url} alt={t("community.posts.imageAlt")} className="h-full w-full object-cover" />
              <button
                type="button"
                data-testid={`composer-remove-image-${image.id}`}
                aria-label={t("community.posts.delete")}
                onClick={() => setImages((prev) => prev.filter((item) => item.id !== image.id))}
                className="absolute right-1 top-1 grid h-5 w-5 place-items-center rounded-full bg-black/60 text-white"
              >
                <X className="h-3 w-3" />
              </button>
            </div>
          ))}
          {images.length < MAX_POST_IMAGES ? (
            <label className="inline-flex h-20 w-20 cursor-pointer flex-col items-center justify-center gap-1 rounded-xl border border-dashed border-black/15 text-[10px] text-flow-mute hover:border-flow-teal">
              <ImagePlus className="h-4 w-4" />
              {uploading ? t("community.posts.uploading") : t("community.posts.images")}
              <input
                type="file"
                data-testid="composer-image-input"
                className="hidden"
                accept={ALLOWED_IMAGE_TYPES.join(",")}
                multiple
                onChange={(event) => {
                  const files = event.target.files;
                  void handleFiles(files);
                  event.target.value = "";
                }}
              />
            </label>
          ) : null}
        </div>
        <p className="mt-1 text-[11px] text-flow-mute">{t("community.posts.imagesHint")}</p>
      </div>

      {error ? (
        <p role="alert" data-testid="composer-error" className="mt-3 rounded-xl bg-red-50 px-3 py-2 text-xs text-red-700">
          {error}
        </p>
      ) : null}

      <div className="mt-4 flex items-center justify-between gap-2">
        <span className="text-[11px] text-flow-mute">
          {initial ? "" : t("community.posts.draftHint")}
        </span>
        <div className="flex gap-2">
          <Button variant="ghost" size="sm" onClick={onCancel}>
            {t("community.posts.cancel")}
          </Button>
          <Button size="sm" disabled={busy || uploading || readonly} onClick={() => void submit()} testId="composer-submit">
            {initial ? t("community.posts.save") : t("community.posts.publish")}
          </Button>
        </div>
      </div>
    </section>
  );
}
