import { useRef, useState } from "react";
import { Camera, Upload } from "lucide-react";
import { communityApi } from "@/api/community";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { formatBeijingTime } from "@/lib/communityTime";
import { MAX_AVATAR_BYTES, previewFile, validateImageFile } from "@/lib/communityMedia";
import type { CommunityUser, Post } from "@/api/communityTypes";
import { CommunityAvatar } from "./CommunityAvatar";

type Props = {
  user: CommunityUser;
  myPosts: Post[];
  onUserUpdated: (user: CommunityUser) => void;
  onOpenPost: (post: Post) => void;
};

const INPUT_CLASS =
  "w-full rounded-xl border border-black/10 bg-white px-3 py-2 text-sm text-flow-ink outline-none focus:border-flow-teal focus:ring-2 focus:ring-flow-teal/20 disabled:bg-black/[0.03] disabled:text-flow-mute";

export function ProfilePanel({ user, myPosts, onUserUpdated, onOpenPost }: Props) {
  const { t } = useLocale();
  const isGuest = user.accountType === "guest";
  const [nickname, setNickname] = useState(user.nickname);
  const [bio, setBio] = useState(user.bio ?? "");
  const [pendingAvatar, setPendingAvatar] = useState<{ file: File; preview: string } | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [saving, setSaving] = useState(false);
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef<HTMLInputElement | null>(null);

  const saveProfile = async () => {
    setError("");
    setNotice("");
    if (isGuest) {
      setError(t("community.profile.guestReadOnly"));
      return;
    }
    const trimmedNick = nickname.trim();
    if (trimmedNick.length < 1 || trimmedNick.length > 32) {
      setError(t("community.profile.nicknameRule"));
      return;
    }
    if (bio.length > 200) {
      setError(t("community.profile.bioRule"));
      return;
    }
    setSaving(true);
    try {
      const res = await communityApi.updateMe({ nickname: trimmedNick, bio });
      onUserUpdated(res.user);
      setNickname(res.user.nickname);
      setBio(res.user.bio ?? "");
      setNotice(t("community.profile.saved"));
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.profile.saveFailed"));
    } finally {
      setSaving(false);
    }
  };

  const uploadFile = async (file: File) => {
    setError("");
    setNotice("");
    setUploading(true);
    try {
      const res = await communityApi.uploadAvatar(file);
      onUserUpdated(res.user);
      setPendingAvatar(null);
      setNotice(t("community.profile.avatarUpdated"));
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.profile.avatarFailed"));
    } finally {
      setUploading(false);
    }
  };

  const pickAvatar = async (file: File | null | undefined) => {
    setError("");
    setNotice("");
    if (!file) return;
    const reason = validateImageFile(file, MAX_AVATAR_BYTES);
    if (reason === "type") {
      setError(t("community.profile.avatarType"));
      return;
    }
    if (reason === "size") {
      setError(t("community.profile.avatarSize"));
      return;
    }
    const preview = await previewFile(file);
    setPendingAvatar({ file, preview });
    // Upload immediately: a second "save" click was easy to miss, which made a
    // chosen avatar look saved while the server still had none.
    if (!isGuest) await uploadFile(file);
  };

  const displayAvatar = pendingAvatar?.preview || user.avatarUrl;

  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
      <section className="rounded-2xl border border-black/5 bg-white/90 p-5 shadow-sm">
        <h2 className="text-base font-semibold text-flow-ink">{t("community.profile.title")}</h2>
        {isGuest ? (
          <p data-testid="profile-guest-note" className="mt-2 rounded-xl bg-flow-amber/12 px-3 py-2 text-xs text-[#a97b24]">
            {t("community.profile.guestReadOnly")}
          </p>
        ) : null}

        <div className="mt-4 flex items-center gap-4">
          <div className="relative">
            {pendingAvatar ? (
              <img
                src={pendingAvatar.preview}
                alt={t("community.profile.avatar")}
                data-testid="profile-avatar-preview"
                className="h-16 w-16 rounded-full object-cover ring-2 ring-white"
              />
            ) : (
              <CommunityAvatar url={displayAvatar} name={user.nickname} size={64} />
            )}
            {!isGuest ? (
              <span className="absolute -bottom-1 -right-1 grid h-6 w-6 place-items-center rounded-full bg-white text-flow-mute shadow ring-1 ring-black/5">
                <Camera className="h-3 w-3" />
              </span>
            ) : null}
          </div>
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-medium text-flow-ink">{user.nickname}</p>
            <p className="mt-0.5 font-mono text-xs text-flow-mute">
              {t("community.profile.bfid")} {user.bfid}
            </p>
            <p className="mt-0.5 text-[11px] text-flow-mute">
              {isGuest ? t("community.auth.guestBadge") : t("community.auth.registeredBadge")}
              {" · "}
              {t("community.profile.joined")} {formatBeijingTime(user.createdAt)}
            </p>
          </div>
        </div>

        {!isGuest ? (
          <div className="mt-3">
            <input
              ref={fileRef}
              type="file"
              data-testid="profile-avatar-input"
              accept="image/png,image/jpeg,image/webp"
              className="hidden"
              onChange={(event) => {
                const file = event.target.files?.[0];
                void pickAvatar(file);
                event.target.value = "";
              }}
            />
            <div className="flex flex-wrap items-center gap-2">
              <Button variant="ghost" size="sm" onClick={() => fileRef.current?.click()}>
                <Upload className="h-3.5 w-3.5" />
                {t("community.profile.uploadAvatar")}
              </Button>
              {uploading ? <span className="text-[11px] text-flow-mute">{t("community.profile.uploading")}</span> : null}
            </div>
            <p className="mt-1 text-[11px] text-flow-mute">{t("community.profile.avatarHint")}</p>
          </div>
        ) : null}

        <div className="mt-4 flex gap-3">
          <div className="flex-1 rounded-xl bg-black/[0.03] px-3 py-2">
            <p className="text-[11px] text-flow-mute">{t("community.profile.followers")}</p>
            <p data-testid="profile-followers" className="text-lg font-semibold text-flow-ink">
              {user.followerCount ?? 0}
            </p>
          </div>
          <div className="flex-1 rounded-xl bg-black/[0.03] px-3 py-2">
            <p className="text-[11px] text-flow-mute">{t("community.profile.following")}</p>
            <p data-testid="profile-following" className="text-lg font-semibold text-flow-ink">
              {user.followingCount ?? 0}
            </p>
          </div>
        </div>

        <div className="mt-4 space-y-3">
          <div>
            <label htmlFor="profile-nickname" className="mb-1 block text-xs text-flow-mute">
              {t("community.profile.nickname")}
            </label>
            <input
              id="profile-nickname"
              data-testid="profile-nickname"
              className={INPUT_CLASS}
              disabled={isGuest}
              maxLength={32}
              value={nickname}
              onChange={(event) => setNickname(event.target.value)}
            />
          </div>
          <div>
            <label htmlFor="profile-bio" className="mb-1 block text-xs text-flow-mute">
              {t("community.profile.bio")}
            </label>
            <textarea
              id="profile-bio"
              data-testid="profile-bio"
              className={`${INPUT_CLASS} min-h-[72px] resize-y`}
              disabled={isGuest}
              maxLength={200}
              value={bio}
              onChange={(event) => setBio(event.target.value)}
            />
          </div>
          {!isGuest ? (
            <Button disabled={saving} onClick={() => void saveProfile()} testId="profile-save">
              {t("community.profile.save")}
            </Button>
          ) : null}
        </div>

        {error ? (
          <p role="alert" data-testid="profile-error" className="mt-3 rounded-xl bg-red-50 px-3 py-2 text-xs text-red-700">
            {error}
          </p>
        ) : null}
        {notice ? (
          <p data-testid="profile-notice" className="mt-3 rounded-xl bg-flow-teal/10 px-3 py-2 text-xs text-flow-teal">
            {notice}
          </p>
        ) : null}
      </section>

      <section className="rounded-2xl border border-black/5 bg-white/90 p-5 shadow-sm">
        <h2 className="text-base font-semibold text-flow-ink">{t("community.profile.myPosts")}</h2>
        {myPosts.length === 0 ? (
          <p className="mt-3 text-sm text-flow-mute">{t("community.profile.noPosts")}</p>
        ) : (
          <ul className="mt-3 space-y-2" data-testid="profile-posts">
            {myPosts.map((post) => (
              <li key={post.id}>
                <button
                  type="button"
                  data-testid={`profile-post-${post.id}`}
                  onClick={() => onOpenPost(post)}
                  className="flex w-full items-center justify-between gap-3 rounded-xl border border-black/5 px-3 py-2 text-left hover:bg-black/[0.03]"
                >
                  <span className="min-w-0">
                    <span className="block truncate text-sm text-flow-ink">{post.title}</span>
                    <span className="block font-mono text-[10px] text-flow-mute">
                      {formatBeijingTime(post.createdAt)}
                    </span>
                  </span>
                  <span
                    data-testid={`profile-post-visibility-${post.id}`}
                    className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] ${
                      post.visibility === "private"
                        ? "bg-black/5 text-flow-mute"
                        : "bg-flow-teal/12 text-flow-teal"
                    }`}
                  >
                    {post.visibility === "private"
                      ? t("community.posts.private")
                      : t("community.posts.public")}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
