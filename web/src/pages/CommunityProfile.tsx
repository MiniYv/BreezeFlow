import { useCallback, useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { ArrowLeft, UserPlus, UserMinus } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Button } from "@/components/ui/Button";
import { communityApi } from "@/api/community";
import type { PortalConfig, UserProfileResponse } from "@/api/communityTypes";
import { useLocale } from "@/i18n";
import { readSession } from "@/lib/communityCache";
import { CommunityAvatar } from "@/components/community/CommunityAvatar";
import { PostCard } from "@/components/community/PostCard";

const DISABLED_CONFIG: PortalConfig = {
  enabled: false,
  ticketsEnabled: false,
  communityEnabled: false,
  communityWsUrl: "",
};

export default function CommunityProfile() {
  const { t } = useLocale();
  const navigate = useNavigate();
  const params = useParams();
  const bfid = params.bfid ?? "";
  const [config, setConfig] = useState<PortalConfig | null>(null);
  const [data, setData] = useState<UserProfileResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [followError, setFollowError] = useState("");
  const [busy, setBusy] = useState(false);
  const [session] = useState(() => readSession());

  useEffect(() => {
    let alive = true;
    communityApi
      .config()
      .then((cfg) => {
        if (alive) setConfig(cfg);
      })
      .catch(() => {
        if (alive) setConfig(DISABLED_CONFIG);
      });
    return () => {
      alive = false;
    };
  }, []);

  const load = useCallback(async () => {
    if (!bfid) return;
    setLoading(true);
    setError("");
    try {
      const res = await communityApi.user(bfid);
      setData(res);
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : t("community.user.loadFailed"));
    } finally {
      setLoading(false);
    }
  }, [bfid, t]);

  const enabled = Boolean(config?.enabled && config?.communityEnabled);

  useEffect(() => {
    if (!enabled) return;
    void load();
  }, [enabled, load]);

  const toggleFollow = async () => {
    if (!data) return;
    setFollowError("");
    setBusy(true);
    try {
      const res = await communityApi.follow(bfid, data.isFollowing);
      setData((prev) =>
        prev ? { ...prev, isFollowing: res.following, followerCount: res.followerCount } : prev,
      );
    } catch (err) {
      setFollowError(err instanceof Error && err.message ? err.message : t("community.user.followFailed"));
    } finally {
      setBusy(false);
    }
  };

  const publicPosts = (data?.posts ?? []).filter((post) => post.visibility !== "private");

  return (
    <AppShell>
      <PageHeader
        title={t("community.user.title")}
        action={
          <Button variant="ghost" size="sm" onClick={() => navigate("/community")}>
            <ArrowLeft className="h-3.5 w-3.5" />
            {t("community.nav.backToCommunity")}
          </Button>
        }
      />

      {!config ? (
        <p className="text-sm text-flow-mute">{t("community.status.loading")}</p>
      ) : !enabled ? (
        <div className="rounded-2xl border border-black/5 bg-white/85 p-6 text-sm text-flow-mute">
          {t("community.nav.disabledText")}
        </div>
      ) : loading && !data ? (
        <p className="text-sm text-flow-mute">{t("community.user.loading")}</p>
      ) : error && !data ? (
        <div className="rounded-2xl border border-black/5 bg-white/85 p-6 text-sm text-red-700" data-testid="user-profile-error">
          {error}
        </div>
      ) : !data ? (
        <p className="text-sm text-flow-mute">{t("community.user.notFound")}</p>
      ) : (
        <div data-testid="user-profile" className="space-y-6">
          <section className="rounded-2xl border border-black/5 bg-white/90 p-5 shadow-sm">
            <div className="flex flex-wrap items-start gap-4">
              <CommunityAvatar url={data.user.avatarUrl} name={data.user.nickname} size={72} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="text-xl font-semibold text-flow-ink">{data.user.nickname}</h2>
                  <span className="rounded-full bg-black/5 px-2 py-0.5 text-[10px] text-flow-mute">
                    {data.user.accountType === "guest"
                      ? t("community.auth.guestBadge")
                      : t("community.auth.registeredBadge")}
                  </span>
                </div>
                <p className="mt-0.5 font-mono text-xs text-flow-mute">
                  {t("community.profile.bfid")} {data.user.bfid}
                </p>
                {data.user.bio ? <p className="mt-2 text-sm text-flow-ink">{data.user.bio}</p> : null}
                <div className="mt-3 flex gap-5 text-sm text-flow-mute">
                  <span>
                    {t("community.user.followers")}{" "}
                    <span data-testid="user-profile-followers" className="font-semibold text-flow-ink">
                      {data.followerCount ?? data.user.followerCount ?? 0}
                    </span>
                  </span>
                  <span>
                    {t("community.user.followingCount")}{" "}
                    <span data-testid="user-profile-following" className="font-semibold text-flow-ink">
                      {data.followingCount ?? data.user.followingCount ?? 0}
                    </span>
                  </span>
                </div>
              </div>
              {!data.isMe && session ? (
                <Button
                  variant={data.isFollowing ? "ghost" : "primary"}
                  size="sm"
                  disabled={busy}
                  onClick={() => void toggleFollow()}
                  testId="user-follow"
                >
                  {data.isFollowing ? <UserMinus className="h-3.5 w-3.5" /> : <UserPlus className="h-3.5 w-3.5" />}
                  {data.isFollowing ? t("community.user.unfollow") : t("community.user.follow")}
                </Button>
              ) : null}
            </div>
            {followError ? (
              <p role="alert" data-testid="user-follow-error" className="mt-3 text-xs text-red-700">
                {followError}
              </p>
            ) : null}
          </section>

          <section>
            <h3 className="mb-3 text-base font-semibold text-flow-ink">{t("community.user.publicPosts")}</h3>
            {publicPosts.length === 0 ? (
              <div className="rounded-2xl border border-dashed border-black/10 bg-white/70 p-8 text-center text-sm text-flow-mute">
                {t("community.user.noPosts")}
              </div>
            ) : (
              <div className="space-y-4" data-testid="user-profile-posts">
                {publicPosts.map((post) => (
                  <PostCard
                    key={post.id}
                    post={post}
                    currentUserId={session?.user.userId}
                    showOpen={false}
                  />
                ))}
              </div>
            )}
          </section>
        </div>
      )}
    </AppShell>
  );
}
