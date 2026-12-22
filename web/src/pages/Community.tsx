import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { Bell, LogOut, Plus, RefreshCw } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Button } from "@/components/ui/Button";
import { Badge } from "@/components/ui/Badge";
import { api } from "@/api/client";
import { communityApi } from "@/api/community";
import type {
  Announcement,
  Channel,
  CommunityNotification,
  CommunityUser,
  PortalConfig,
  Post,
  Reply,
  Visibility,
} from "@/api/communityTypes";
import { useLocale } from "@/i18n";
import {
  clearSession,
  clearUserCache,
  markAnnouncementReadLocal,
  readCache,
  readCacheSavedAt,
  readReadAnnouncements,
  readReadNotifications,
  markNotificationsReadLocal,
  readSession,
  userCacheKey,
  writeCache,
  writeSession,
  type CommunitySession,
} from "@/lib/communityCache";
import { createCommunityRealtime, type RealtimeEvent, type RealtimeStatus } from "@/lib/communityRealtime";
import { formatBeijingTime, toDate } from "@/lib/communityTime";
import { CommunityAuth } from "@/components/community/CommunityAuth";
import { ChannelList } from "@/components/community/ChannelList";
import { AnnouncementBanner, AnnouncementList, AnnouncementModal } from "@/components/community/AnnouncementBanner";
import { PostCard } from "@/components/community/PostCard";
import { PostComposer, type ComposerInput } from "@/components/community/PostComposer";
import { PostDetail } from "@/components/community/PostDetail";
import { ProfilePanel } from "@/components/community/ProfilePanel";
import { InboxPanel } from "@/components/community/InboxPanel";
import { CommunityAvatar } from "@/components/community/CommunityAvatar";
import { formatUnreadCount } from "@/components/community/NotificationBell";
import { TicketsPanel } from "@/components/tickets/TicketsPanel";

export type CommunityTab = "channels" | "announcements" | "messages" | "tickets" | "profile";

type DetailState = { post: Post; replies: Reply[]; loading: boolean };

const TABS: CommunityTab[] = ["channels", "announcements", "messages", "tickets", "profile"];
const KNOWN_TABS = new Set<string>(TABS);

const DISABLED_CONFIG: PortalConfig = {
  enabled: false,
  ticketsEnabled: false,
  communityEnabled: false,
  communityWsUrl: "",
};

function tabFromQuery(search: string, fallback: CommunityTab): CommunityTab {
  const raw = new URLSearchParams(search).get("tab");
  return raw && KNOWN_TABS.has(raw) ? (raw as CommunityTab) : fallback;
}

function mergeById<T extends { id: string }>(current: T[], incoming: T[]): T[] {
  // Incoming server rows win (new status/avatar/body), while older cached rows
  // that fall outside the latest-100 page survive. Local cache is unlimited.
  const incomingIds = new Set(incoming.map((item) => item.id));
  return [...incoming, ...current.filter((item) => !incomingIds.has(item.id))];
}

function timeMs(value: unknown): number {
  const date = toDate(value as number | string | null | undefined);
  return date ? date.getTime() : 0;
}

function mergeAnnouncements(current: Announcement[], incoming: Announcement[]): Announcement[] {
  return mergeById(current, incoming).sort((a, b) => {
    const pin = Number(Boolean(b.pinned)) - Number(Boolean(a.pinned));
    return pin !== 0 ? pin : timeMs(b.createdAt) - timeMs(a.createdAt);
  });
}

function mergeNotifications(
  current: CommunityNotification[],
  incoming: CommunityNotification[],
): CommunityNotification[] {
  return mergeById(current, incoming).sort((a, b) => timeMs(b.createdAt) - timeMs(a.createdAt));
}

function findPost(posts: Record<string, Post[]>, id: string): Post | undefined {
  for (const list of Object.values(posts)) {
    const match = list.find((item) => item.id === id);
    if (match) return match;
  }
  return undefined;
}

type Props = { initialTab?: CommunityTab };

export default function Community({ initialTab = "channels" }: Props) {
  const { t } = useLocale();
  const navigate = useNavigate();
  const location = useLocation();
  const routeMatch = location.pathname.match(/^\/community\/post\/([^/]+)$/);
  const routePostId = routeMatch ? decodeURIComponent(routeMatch[1]) : "";

  const [config, setConfig] = useState<PortalConfig | null>(null);
  const [tab, setTab] = useState<CommunityTab>(() => tabFromQuery(location.search, initialTab));

  useEffect(() => {
    setTab(tabFromQuery(location.search, initialTab));
  }, [location.search, initialTab]);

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

  const [session, setSession] = useState<CommunitySession | null>(() => readSession());
  const user = session?.user ?? null;
  const token = session?.token ?? "";
  const userKey = userCacheKey(user);

  const [channels, setChannels] = useState<Channel[]>([]);
  const [postsByChannel, setPostsByChannel] = useState<Record<string, Post[]>>({});
  const [nextCursors, setNextCursors] = useState<Record<string, string | undefined>>({});
  const [activeChannelId, setActiveChannelId] = useState("");
  const [announcements, setAnnouncements] = useState<Announcement[]>([]);
  const [announcementModalId, setAnnouncementModalId] = useState<string | null>(null);
  const [notifications, setNotifications] = useState<CommunityNotification[]>([]);
  const [unreadCount, setUnreadCount] = useState(0);
  const [readAnnIds, setReadAnnIds] = useState<string[]>([]);
  const [myPosts, setMyPosts] = useState<Post[]>([]);
  const [offline, setOffline] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [savedAt, setSavedAt] = useState<number | null>(null);
  const [detail, setDetail] = useState<DetailState | null>(null);
  const [composerOpen, setComposerOpen] = useState(false);
  const [editingPost, setEditingPost] = useState<Post | null>(null);
  const [wsStatus, setWsStatus] = useState<RealtimeStatus>("idle");
  const [authOpen, setAuthOpen] = useState(false);
  // The auto-guest call can land after the visitor opened the auth modal; the
  // ref lets that in-flight result be ignored instead of closing the form.
  const authOpenRef = useRef(false);
  authOpenRef.current = authOpen;
  const guestAttempted = useRef(false);

  const channelsRef = useRef<Channel[]>([]);
  const postsRef = useRef<Record<string, Post[]>>({});
  const nextCursorsRef = useRef<Record<string, string | undefined>>({});
  const activeChannelRef = useRef("");
  const announcementsRef = useRef<Announcement[]>([]);
  const notificationsRef = useRef<CommunityNotification[]>([]);
  const unreadRef = useRef(0);
  const localReadNotifRef = useRef<Set<string>>(new Set());
  const myPostsRef = useRef<Post[]>([]);
  const detailRef = useRef<DetailState | null>(null);
  const userKeyRef = useRef(userKey);
  userKeyRef.current = userKey;
  detailRef.current = detail;

  const persist = useCallback((slice: string, value: unknown) => {
    const key = userKeyRef.current;
    if (key) writeCache(key, slice, value);
  }, []);

  const commitChannels = useCallback(
    (next: Channel[]) => {
      // Announcements have their own tab; keep the read-only announcement
      // channel out of the feed so it never opens as an empty channel.
      const visible = next.filter((channel) => !channel.isAnnouncement);
      channelsRef.current = visible;
      setChannels(visible);
      persist("channels", visible);
    },
    [persist],
  );

  const commitPosts = useCallback(
    (next: Record<string, Post[]>) => {
      postsRef.current = next;
      setPostsByChannel(next);
      persist("postsByChannel", next);
    },
    [persist],
  );

  const commitAnnouncements = useCallback(
    (next: Announcement[]) => {
      const merged = mergeAnnouncements(announcementsRef.current, next);
      announcementsRef.current = merged;
      setAnnouncements(merged);
      persist("announcements", merged);
    },
    [persist],
  );

  const commitNotifications = useCallback(
    (next: CommunityNotification[], unread: number) => {
      const localRead = localReadNotifRef.current;
      const forced = next.filter((item) => localRead.has(item.id) && !item.read).length;
      const marked = next.map((item) => (localRead.has(item.id) ? { ...item, read: true } : item));
      const merged = mergeNotifications(notificationsRef.current, marked).map((item) =>
        localRead.has(item.id) ? { ...item, read: true } : item,
      );
      const effective = Math.max(0, Number(unread) - forced);
      notificationsRef.current = merged;
      unreadRef.current = effective;
      setNotifications(merged);
      setUnreadCount(effective);
      persist("notifications", { notifications: merged, unreadCount: effective });
    },
    [persist],
  );

  const commitMyPosts = useCallback(
    (next: Post[]) => {
      myPostsRef.current = next;
      setMyPosts(next);
      persist("myPosts", next);
    },
    [persist],
  );

  const commitActiveChannel = useCallback((id: string) => {
    activeChannelRef.current = id;
    setActiveChannelId(id);
  }, []);

  const acceptSession = useCallback((next: CommunitySession) => {
    writeSession(next);
    setSession(next);
    setOffline(false);
    // Mirror the identity into the daemon so presence stays online with the
    // browser closed.
    void communityApi.sessionSave(next.token, next.user).catch(() => undefined);
  }, []);

  // Refresh the profile from the server so another device's changes show up.
  useEffect(() => {
    if (!token) return;
    let alive = true;
    communityApi
      .me()
      .then((res) => {
        if (!alive) return;
        const current = readSession();
        if (!current || current.token !== token) return;
        const next: CommunitySession = { token, user: res.user };
        writeSession(next);
        setSession(next);
      })
      .catch((err: unknown) => {
        if (!alive) return;
        const status = (err as { status?: number } | null)?.status;
        if (status === 401) {
          clearSession();
          setSession(null);
        }
      });
    return () => {
      alive = false;
    };
  }, [token]);

  // Hydrate everything from local cache first, then let the fetches refresh it.
  useEffect(() => {
    if (!userKey) {
      channelsRef.current = [];
      setChannels([]);
      postsRef.current = {};
      setPostsByChannel({});
      nextCursorsRef.current = {};
      setNextCursors({});
      activeChannelRef.current = "";
      setActiveChannelId("");
      announcementsRef.current = [];
      setAnnouncements([]);
      notificationsRef.current = [];
      unreadRef.current = 0;
      localReadNotifRef.current = new Set();
      setNotifications([]);
      setUnreadCount(0);
      myPostsRef.current = [];
      setMyPosts([]);
      setReadAnnIds([]);
      setDetail(null);
      setComposerOpen(false);
      setEditingPost(null);
      setSavedAt(null);
      return;
    }
    const cachedChannels = (readCache<Channel[]>(userKey, "channels") ?? []).filter(
      (channel) => !channel.isAnnouncement,
    );
    channelsRef.current = cachedChannels;
    setChannels(cachedChannels);
    const cachedPosts = readCache<Record<string, Post[]>>(userKey, "postsByChannel") ?? {};
    postsRef.current = cachedPosts;
    setPostsByChannel(cachedPosts);
    const cachedAnn = readCache<Announcement[]>(userKey, "announcements") ?? [];
    announcementsRef.current = cachedAnn;
    setAnnouncements(cachedAnn);
    localReadNotifRef.current = new Set(readReadNotifications(userKey));
    const cachedNotif = readCache<{ notifications: CommunityNotification[]; unreadCount: number }>(
      userKey,
      "notifications",
    );
    const notifList = cachedNotif?.notifications ?? [];
    notificationsRef.current = notifList;
    setNotifications(notifList);
    const cachedUnread = Number(cachedNotif?.unreadCount) || 0;
    unreadRef.current = cachedUnread;
    setUnreadCount(cachedUnread);
    const cachedMine = readCache<Post[]>(userKey, "myPosts") ?? [];
    myPostsRef.current = cachedMine;
    setMyPosts(cachedMine);
    setReadAnnIds(readReadAnnouncements(userKey));
    setSavedAt(readCacheSavedAt(userKey));
    const currentActive = activeChannelRef.current;
    if (cachedChannels.length > 0 && (!currentActive || !cachedChannels.some((c) => c.id === currentActive))) {
      activeChannelRef.current = cachedChannels[0].id;
      setActiveChannelId(cachedChannels[0].id);
    } else if (cachedChannels.length === 0) {
      activeChannelRef.current = "";
      setActiveChannelId("");
    }
  }, [userKey]);

  const refreshNotifications = useCallback(async () => {
    if (!userKeyRef.current) return;
    try {
      const res = await communityApi.notifications(100);
      commitNotifications(res.notifications ?? [], Number(res.unreadCount) || 0);
    } catch {
      setOffline(true);
    }
  }, [commitNotifications]);

  const refreshAnnouncements = useCallback(async () => {
    if (!userKeyRef.current) return;
    try {
      const res = await communityApi.announcements(100);
      commitAnnouncements(res.announcements ?? []);
    } catch {
      setOffline(true);
    }
  }, [commitAnnouncements]);

  const refreshFeed = useCallback(async () => {
    if (!userKeyRef.current) return;
    setRefreshing(true);
    try {
      const [chRes, annRes, notifRes] = await Promise.all([
        communityApi.channels(),
        communityApi.announcements(100),
        communityApi.notifications(100),
      ]);
      const nextChannels = (chRes.channels ?? []).filter((channel) => !channel.isAnnouncement);
      commitChannels(nextChannels);
      if (nextChannels.length > 0) {
        const active = activeChannelRef.current;
        if (!active || !nextChannels.some((c) => c.id === active)) commitActiveChannel(nextChannels[0].id);
      }
      commitAnnouncements(annRes.announcements ?? []);
      commitNotifications(notifRes.notifications ?? [], Number(notifRes.unreadCount) || 0);
      setOffline(false);
      setSavedAt(Date.now());
    } catch {
      setOffline(true);
    } finally {
      setRefreshing(false);
    }
  }, [commitActiveChannel, commitAnnouncements, commitChannels, commitNotifications]);

  useEffect(() => {
    if (!token) return;
    void refreshFeed();
  }, [token, refreshFeed]);

  const loadChannelPosts = useCallback(
    async (channelId: string, cursor?: string, _append = false) => {
      if (!userKeyRef.current || !channelId) return;
      try {
        const res = await communityApi.posts(channelId, cursor, 100);
        const incoming = res.posts ?? [];
        const current = postsRef.current[channelId] ?? [];
        const merged = mergeById(current, incoming);
        commitPosts({ ...postsRef.current, [channelId]: merged });
        const nextCursors = { ...nextCursorsRef.current, [channelId]: res.nextCursor || undefined };
        nextCursorsRef.current = nextCursors;
        setNextCursors(nextCursors);
        setOffline(false);
        setSavedAt(Date.now());
      } catch {
        setOffline(true);
      }
    },
    [commitPosts],
  );

  useEffect(() => {
    if (!token || !activeChannelId) return;
    void loadChannelPosts(activeChannelId);
  }, [token, activeChannelId, loadChannelPosts]);

  const loadMyPosts = useCallback(async () => {
    if (!token || !user?.userId) return;
    try {
      const channelList = channelsRef.current.length
        ? channelsRef.current
        : ((await communityApi.channels()).channels ?? []).filter((channel) => !channel.isAnnouncement);
      const pages = await Promise.all(
        channelList.map((channel) =>
          communityApi
            .posts(channel.id, undefined, 100)
            .then((res) => res.posts ?? [])
            .catch(() => [] as Post[]),
        ),
      );
      const seen = new Set<string>();
      const mine: Post[] = [];
      for (const list of pages) {
        for (const post of list) {
          if (post.author?.userId === user.userId && !seen.has(post.id)) {
            seen.add(post.id);
            mine.push(post);
          }
        }
      }
      commitMyPosts(mergeById(myPostsRef.current, mine));
    } catch {
      setOffline(true);
    }
  }, [token, user?.userId, commitMyPosts]);

  useEffect(() => {
    if (tab === "profile" && token) void loadMyPosts();
  }, [tab, token, loadMyPosts]);

  const unreadAnnouncements = useMemo(
    () => announcements.filter((item) => !readAnnIds.includes(item.id)),
    [announcements, readAnnIds],
  );

  const markAnnouncementRead = useCallback((id: string) => {
    const key = userKeyRef.current;
    if (!key) return;
    setReadAnnIds(markAnnouncementReadLocal(key, id));
  }, []);


  const markNotificationRead = useCallback(
    async (id: string) => {
      const current = notificationsRef.current;
      if (!current.some((item) => item.id === id && !item.read)) return;
      const key = userKeyRef.current;
      if (key) markNotificationsReadLocal(key, [id]);
      localReadNotifRef.current.add(id);
      const next = current.map((item) => (item.id === id ? { ...item, read: true } : item));
      commitNotifications(next, Math.max(0, unreadRef.current - 1));
      try {
        const res = await communityApi.readNotifications({ ids: [id] });
        if (typeof res.unreadCount === "number") {
          commitNotifications(notificationsRef.current, Number(res.unreadCount) || 0);
        }
      } catch {
        setOffline(true);
      }
    },
    [commitNotifications],
  );

  // Opening the underlying item counts as reading its notifications too, so
  // the bell/messages badge never keeps counting an already-seen announcement
  // or post after a panel restart.
  const markRelatedNotificationsRead = useCallback(
    (predicate: (payload: Record<string, unknown>, type: string) => boolean) => {
      const ids = notificationsRef.current
        .filter((item) => !item.read && predicate(item.payload ?? {}, item.type))
        .map((item) => item.id);
      if (ids.length === 0) return;
      const key = userKeyRef.current;
      if (key) markNotificationsReadLocal(key, ids);
      ids.forEach((id) => localReadNotifRef.current.add(id));
      const idSet = new Set(ids);
      const next = notificationsRef.current.map((item) =>
        idSet.has(item.id) ? { ...item, read: true } : item,
      );
      commitNotifications(next, Math.max(0, unreadRef.current - ids.length));
      void communityApi
        .readNotifications({ ids })
        .then((res) => {
          if (typeof res.unreadCount === "number") {
            commitNotifications(notificationsRef.current, Number(res.unreadCount) || 0);
          }
        })
        .catch(() => undefined);
    },
    [commitNotifications],
  );

  const openAnnouncement = useCallback((id: string) => {
    const key = userKeyRef.current;
    if (key) setReadAnnIds(markAnnouncementReadLocal(key, id));
    setAnnouncementModalId(id);
    markRelatedNotificationsRead(
      (payload, type) => type === "announcement.published" && String(payload.announcementId ?? "") === id,
    );
  }, [markRelatedNotificationsRead]);

  const openPost = useCallback(
    (post: Post) => {
      markRelatedNotificationsRead(
        (payload, type) =>
          ["reply.created", "post.liked"].includes(type) && String(payload.postId ?? "") === post.id,
      );
      navigate(`/community/post/${encodeURIComponent(post.id)}`);
    },
    [navigate, markRelatedNotificationsRead],
  );

  const markAllNotificationsRead = useCallback(async () => {
    const key = userKeyRef.current;
    if (key) markNotificationsReadLocal(key, notificationsRef.current.map((item) => item.id));
    notificationsRef.current.forEach((item) => localReadNotifRef.current.add(item.id));
    const next = notificationsRef.current.map((item) => ({ ...item, read: true }));
    commitNotifications(next, 0);
    try {
      const res = await communityApi.readNotifications({ all: true });
      if (typeof res.unreadCount === "number") {
        commitNotifications(notificationsRef.current, Number(res.unreadCount) || 0);
      }
    } catch {
      setOffline(true);
    }
  }, [commitNotifications]);

  const upsertPost = useCallback(
    (post: Post) => {
      if (!post || typeof post.id !== "string") return;
      const me = readSession()?.user;
      if (post.visibility === "private" && post.author?.userId !== me?.userId) return;
      const current = postsRef.current;
      const next: Record<string, Post[]> = { ...current };
      let changed = false;
      for (const channelId of Object.keys(current)) {
        const list = current[channelId];
        const index = list.findIndex((item) => item.id === post.id);
        if (index >= 0) {
          const copy = [...list];
          copy[index] = { ...copy[index], ...post };
          next[channelId] = copy;
          changed = true;
        } else if (channelId === post.channelId) {
          next[channelId] = [post, ...list];
          changed = true;
        }
      }
      if (changed) commitPosts(next);
      const mine = myPostsRef.current;
      if (me && post.author?.userId === me.userId) {
        const exists = mine.some((item) => item.id === post.id);
        commitMyPosts(
          exists ? mine.map((item) => (item.id === post.id ? { ...item, ...post } : item)) : [post, ...mine],
        );
      }
      setDetail((prev) => (prev && prev.post.id === post.id ? { ...prev, post: { ...prev.post, ...post } } : prev));
    },
    [commitPosts, commitMyPosts],
  );

  const removePost = useCallback(
    (id: string) => {
      const current = postsRef.current;
      const next: Record<string, Post[]> = {};
      let changed = false;
      for (const [channelId, list] of Object.entries(current)) {
        if (list.some((item) => item.id === id)) {
          next[channelId] = list.filter((item) => item.id !== id);
          changed = true;
        } else {
          next[channelId] = list;
        }
      }
      if (changed) commitPosts(next);
      const mine = myPostsRef.current;
      if (mine.some((item) => item.id === id)) {
        commitMyPosts(mine.filter((item) => item.id !== id));
      }
      setDetail((prev) => (prev && prev.post.id === id ? null : prev));
    },
    [commitPosts, commitMyPosts],
  );

  const updatePostFields = useCallback(
    (id: string, patch: Partial<Post>) => {
      const current = postsRef.current;
      const next: Record<string, Post[]> = {};
      let changed = false;
      for (const [channelId, list] of Object.entries(current)) {
        if (list.some((item) => item.id === id)) {
          next[channelId] = list.map((item) => (item.id === id ? { ...item, ...patch } : item));
          changed = true;
        } else {
          next[channelId] = list;
        }
      }
      if (changed) commitPosts(next);
      const mine = myPostsRef.current;
      if (mine.some((item) => item.id === id)) {
        commitMyPosts(mine.map((item) => (item.id === id ? { ...item, ...patch } : item)));
      }
      setDetail((prev) => (prev && prev.post.id === id ? { ...prev, post: { ...prev.post, ...patch } } : prev));
    },
    [commitPosts, commitMyPosts],
  );

  const bumpReplyCount = useCallback(
    (postId: string) => {
      const post = findPost(postsRef.current, postId) ?? (detailRef.current?.post.id === postId ? detailRef.current.post : undefined);
      if (post) updatePostFields(postId, { replyCount: post.replyCount + 1 });
    },
    [updatePostFields],
  );

  const pollResync = useCallback(async () => {
    if (!userKeyRef.current) return;
    try {
      const [annRes, notifRes, chRes] = await Promise.all([
        communityApi.announcements(100),
        communityApi.notifications(100),
        communityApi.channels(),
      ]);
      commitAnnouncements(annRes.announcements ?? []);
      commitNotifications(notifRes.notifications ?? [], Number(notifRes.unreadCount) || 0);
      const nextChannels = chRes.channels ?? [];
      commitChannels(nextChannels);
      const active = activeChannelRef.current || nextChannels[0]?.id || "";
      if (active && active !== activeChannelRef.current) {
        commitActiveChannel(active);
      } else if (active) {
        await loadChannelPosts(active);
      }
      setOffline(false);
    } catch {
      setOffline(true);
    }
  }, [commitAnnouncements, commitNotifications, commitChannels, commitActiveChannel, loadChannelPosts]);

  const pollResyncRef = useRef(pollResync);
  pollResyncRef.current = pollResync;

  const handleEventRef = useRef<(event: RealtimeEvent) => void>(() => undefined);
  handleEventRef.current = (event: RealtimeEvent) => {
    const data = (event.data ?? {}) as Record<string, unknown>;
    switch (event.type) {
      case "post.created":
      case "post.updated": {
        const post = (data.post ?? data) as Post | undefined;
        if (post && typeof post.id === "string") upsertPost(post);
        else if (activeChannelRef.current) void loadChannelPosts(activeChannelRef.current);
        break;
      }
      case "post.deleted": {
        const id = typeof data.id === "string" ? data.id : typeof data.postId === "string" ? data.postId : "";
        if (id) removePost(id);
        break;
      }
      case "reply.created": {
        const reply = (data.reply ?? data) as Reply | undefined;
        const postId = typeof data.postId === "string" ? data.postId : reply?.postId ?? "";
        if (reply && typeof reply.id === "string" && postId) {
          const knownCount = typeof data.replyCount === "number" ? data.replyCount : undefined;
          setDetail((prev) => {
            if (!prev || prev.post.id !== postId) return prev;
            if (prev.replies.some((item) => item.id === reply.id)) return prev;
            const replyCount = knownCount ?? prev.post.replyCount + 1;
            return { ...prev, post: { ...prev.post, replyCount }, replies: [...prev.replies, reply] };
          });
          if (knownCount !== undefined) updatePostFields(postId, { replyCount: knownCount });
          else bumpReplyCount(postId);
        } else if (postId) {
          void loadChannelPosts(activeChannelRef.current);
        }
        break;
      }
      case "post.liked": {
        const post = data.post as Post | undefined;
        if (post && typeof post.id === "string") {
          upsertPost(post);
          break;
        }
        const postId = typeof data.postId === "string" ? data.postId : typeof data.id === "string" ? data.id : "";
        const likeCount = typeof data.likeCount === "number" ? data.likeCount : undefined;
        const liked = typeof data.liked === "boolean" ? data.liked : undefined;
        // The event carries the liker's userId; only apply likedByMe for ourselves.
        const me = readSession()?.user;
        const mine = typeof data.userId === "string" && Boolean(me) && data.userId === me?.userId;
        if (postId && (likeCount !== undefined || (liked !== undefined && mine))) {
          updatePostFields(postId, {
            ...(likeCount !== undefined ? { likeCount } : {}),
            ...(liked !== undefined && mine ? { likedByMe: liked } : {}),
          });
        }
        break;
      }
      case "announcement.published":
        void refreshAnnouncements();
        break;
      case "notification.created":
        void refreshNotifications();
        break;
      default:
        void pollResyncRef.current();
        break;
    }
  };

  // The realtime connection only depends on identity and config; handlers read
  // the latest state through refs so reconnects never happen on state changes.
  useEffect(() => {
    if (!token || !config || !config.enabled || !config.communityEnabled || !config.communityWsUrl) return;
    const handle = createCommunityRealtime({
      url: config.communityWsUrl,
      token,
      onStatus: (status) => setWsStatus(status),
      onEvent: (event) => handleEventRef.current(event),
      onPoll: () => {
        void pollResyncRef.current();
      },
    });
    return () => {
      handle.stop();
      setWsStatus("idle");
    };
  }, [token, config]);

  useEffect(() => {
    if (!token) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState === "hidden") return;
      void refreshNotifications();
      void refreshAnnouncements();
    }, 60000);
    return () => window.clearInterval(timer);
  }, [token, refreshNotifications, refreshAnnouncements]);

  const toggleLike = useCallback(
    async (post: Post) => {
      const nextLiked = !post.likedByMe;
      updatePostFields(post.id, {
        likedByMe: nextLiked,
        likeCount: Math.max(0, post.likeCount + (nextLiked ? 1 : -1)),
      });
      try {
        // The API takes the current state and turns it into POST (like) or DELETE (unlike).
        const res = await communityApi.likePost(post.id, post.likedByMe);
        updatePostFields(post.id, { likedByMe: res.liked, likeCount: res.likeCount });
      } catch {
        updatePostFields(post.id, { likedByMe: post.likedByMe, likeCount: post.likeCount });
        setOffline(true);
      }
    },
    [updatePostFields],
  );

  const toggleVisibility = useCallback(
    async (post: Post) => {
      const nextVisibility: Visibility = post.visibility === "private" ? "public" : "private";
      try {
        const res = await communityApi.updatePost(post.id, { visibility: nextVisibility });
        upsertPost(res.post ?? { ...post, visibility: nextVisibility });
      } catch {
        setOffline(true);
      }
    },
    [upsertPost],
  );

  const deletePost = useCallback(
    async (post: Post) => {
      if (!window.confirm(t("community.posts.deleteConfirm"))) return;
      try {
        await communityApi.deletePost(post.id);
        removePost(post.id);
        if (editingPost?.id === post.id) {
          setEditingPost(null);
          setComposerOpen(false);
        }
      } catch {
        setOffline(true);
      }
    },
    [t, removePost, editingPost?.id],
  );


  useEffect(() => {
    if (!routePostId) return;
    setTab("channels");
    setComposerOpen(false);
    setEditingPost(null);
    const cached = readCache<{ post: Post; replies: Reply[] }>(userKeyRef.current, `post:${routePostId}`);
    if (cached) {
      setDetail({ post: cached.post, replies: cached.replies ?? [], loading: true });
    }
    let alive = true;
    void communityApi
      .post(routePostId)
      .then((res) => {
        if (!alive) return;
        const next = { post: res.post, replies: res.replies ?? [], loading: false };
        setDetail(next);
        if (userKeyRef.current) writeCache(userKeyRef.current, `post:${routePostId}`, next);
        setOffline(false);
      })
      .catch(() => {
        if (!alive) return;
        setDetail((prev) => (prev ? { ...prev, loading: false } : prev));
        setOffline(true);
      });
    return () => {
      alive = false;
    };
  }, [routePostId]);

  const submitReply = useCallback(
    async (content: string) => {
      const current = detailRef.current;
      if (!current) return;
      const res = await communityApi.createReply(current.post.id, content);
      setDetail((prev) => {
        if (!prev || prev.post.id !== current.post.id) return prev;
        const replies = prev.replies.some((item) => item.id === res.reply.id)
          ? prev.replies
          : [...prev.replies, res.reply];
        const replyCount = typeof res.replyCount === "number" ? res.replyCount : replies.length;
        return { ...prev, post: { ...prev.post, replyCount }, replies };
      });
      updatePostFields(current.post.id, {
        replyCount:
          typeof res.replyCount === "number" ? res.replyCount : current.post.replyCount + 1,
      });
    },
    [updatePostFields],
  );

  const deleteReply = useCallback(
    async (replyId: string) => {
      const current = detailRef.current;
      if (!current) return;
      await communityApi.deleteReply(current.post.id, replyId);
      setDetail((prev) =>
        prev && prev.post.id === current.post.id
          ? {
              ...prev,
              replies: prev.replies.filter((item) => item.id !== replyId),
              post: { ...prev.post, replyCount: Math.max(0, prev.post.replyCount - 1) },
            }
          : prev,
      );
      updatePostFields(current.post.id, {
        replyCount: Math.max(0, current.post.replyCount - 1),
      });
    },
    [updatePostFields],
  );

  const openNewPost = () => {
    setEditingPost(null);
    setComposerOpen(true);
    setDetail(null);
    setTab("channels");
  };

  const openEditPost = (post: Post) => {
    setEditingPost(post);
    setComposerOpen(true);
    setDetail(null);
    setTab("channels");
    if (post.channelId) commitActiveChannel(post.channelId);
  };

  const savePost = useCallback(
    async (input: ComposerInput) => {
      if (editingPost) {
        const res = await communityApi.updatePost(editingPost.id, {
          title: input.title,
          contentMarkdown: input.contentMarkdown,
          imageIds: input.imageIds,
          visibility: input.visibility,
        });
        upsertPost(res.post);
        setEditingPost(null);
        setComposerOpen(false);
        return;
      }
      const res = await communityApi.createPost({
        channelId: input.channelId,
        title: input.title,
        contentMarkdown: input.contentMarkdown,
        imageIds: input.imageIds,
        visibility: input.visibility,
      });
      const created = res.post;
      if (created) {
        const target = created.channelId || input.channelId;
        if (activeChannelRef.current === target) {
          const list = postsRef.current[target] ?? [];
          if (list.some((item) => item.id === created.id)) upsertPost(created);
          else commitPosts({ ...postsRef.current, [target]: [created, ...list] });
          const me = readSession()?.user;
          if (me && created.author?.userId === me.userId) {
            const mine = myPostsRef.current;
            if (!mine.some((item) => item.id === created.id)) commitMyPosts([created, ...mine]);
          }
        } else {
          commitActiveChannel(target);
          upsertPost(created);
        }
      } else {
        void loadChannelPosts(input.channelId);
      }
      setTab("channels");
      setComposerOpen(false);
    },
    [editingPost, upsertPost, commitPosts, commitMyPosts, commitActiveChannel, loadChannelPosts],
  );

  const logout = async () => {
    const key = userKeyRef.current;
    try {
      await communityApi.logout();
    } catch {
      // Local logout still proceeds when the portal is unreachable.
    }
    if (key) clearUserCache(key);
    clearSession();
    void communityApi.sessionClear().catch(() => undefined);
    setSession(null);
    setAuthOpen(true);
    setTab(config?.communityEnabled ? "channels" : "tickets");
  };

  const handleUserUpdated = useCallback((next: CommunityUser) => {
    const current = readSession();
    if (!current) return;
    const updated: CommunitySession = { token: current.token, user: next };
    writeSession(updated);
    setSession(updated);
  }, []);

  useEffect(() => {
    if (!token) return;
    let alive = true;
    const requestToken = readSession()?.token ?? token;
    void communityApi
      .me()
      .then((res) => {
        if (!alive || !res?.user) return;
        const current = readSession();
        // A stale /me response from the previous account must never overwrite
        // the newly registered/logged-in account's session.
        if (!current || current.token !== requestToken) return;
        const updated: CommunitySession = { token: current.token, user: res.user };
        writeSession(updated);
        setSession(updated);
      })
      .catch(() => {
        // Keep the cached session offline; the profile page still works locally.
      });
    return () => {
      alive = false;
    };
  }, [token]);

  const showCommunity = Boolean(config?.enabled && config.communityEnabled);

  // Guest is the default identity: opening the community never asks the
  // visitor to choose, it creates/keeps a guest session automatically.
  useEffect(() => {
    if (!showCommunity || session || authOpen || guestAttempted.current) return;
    guestAttempted.current = true;
    let alive = true;
    // A session kept by the daemon wins over creating a new guest, so the same
    // community identity survives a browser storage reset.
    communityApi
      .sessionLoad()
      .then((kept) => {
        if (!alive) return;
        if (kept.hasSession && kept.token && kept.user) {
          acceptSession({ token: kept.token, user: kept.user as CommunitySession["user"] });
          return;
        }
        return communityApi.guest().then((res) => {
          if (!alive || authOpenRef.current) return;
          acceptSession({ token: res.token, user: res.user });
        });
      })
      .catch(() => {
        if (alive) setAuthOpen(true);
      });
    return () => {
      alive = false;
    };
  }, [showCommunity, session, authOpen, acceptSession]);
  // Telemetry is reported automatically while a community session exists; the
  // admin console therefore sees real numbers instead of "unauthorized" rows.
  useEffect(() => {
    if (!token) return;
    let stopped = false;
    const report = async () => {
      try {
        const [sys, st] = await Promise.all([api.system(), api.state()]);
        if (stopped) return;
        const instances = st.instances ?? [];
        await communityApi.telemetry({
          qqVersion: instances.find((item) => item.uin > 0)?.uin ? "" : "",
          online: instances.some((item) => item.online),
          memoryMB: Math.max(0, Math.round((sys.memUsed || 0) / (1024 * 1024))),
          cpuPercent: Math.max(0, Math.min(100, Number(sys.cpuPercent) || 0)),
          os: sys.os || "",
          instances: instances.length,
        });
      } catch {
        // Reporting is best effort; the next beat retries.
      }
    };
    void report();
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") void report();
    }, 5 * 60 * 1000);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [token]);

  const showTickets = Boolean(config?.enabled && config.ticketsEnabled);
  const tabs = TABS.filter((item) => (item === "tickets" ? showTickets : showCommunity));

  useEffect(() => {
    if (!config) return;
    if (tabs.length > 0 && !tabs.includes(tab)) setTab(tabs[0]);
    // tabs is derived from config each render; config/tab are the real inputs.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [config, tab]);

  if (!config) {
    return (
      <AppShell>
        <div className="grid min-h-[40vh] place-items-center text-sm text-flow-mute">
          {t("community.nav.loading")}
        </div>
      </AppShell>
    );
  }

  if (!showCommunity && !showTickets) {
    return (
      <AppShell>
        <PageHeader title={t("community.nav.title")} />
        <div className="rounded-2xl border border-black/5 bg-white/85 p-6">
          <p className="text-sm font-semibold text-flow-ink">{t("community.nav.disabledTitle")}</p>
          <p className="mt-1 text-sm text-flow-mute">{t("community.nav.disabledText")}</p>
        </div>
      </AppShell>
    );
  }

  const activeChannel = channels.find((channel) => channel.id === activeChannelId) ?? null;
  const activePosts = postsByChannel[activeChannelId] ?? [];
  const activeWritable = !activeChannel || activeChannel.postingEnabled;

  const statusText =
    wsStatus === "connected"
      ? t("community.status.live")
      : wsStatus === "polling"
        ? t("community.status.polling")
        : wsStatus === "connecting" || wsStatus === "reconnecting"
          ? t("community.status.reconnecting")
          : "";

  const tabLabel = (item: CommunityTab): string => t(`community.tabs.${item}`);

  const renderChannels = () => (
    <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)] xl:grid-cols-[220px_minmax(0,1fr)_260px]">
      <aside className="space-y-3">
        <ChannelList channels={channels} activeId={activeChannelId} onSelect={(id) => { commitActiveChannel(id); setDetail(null); }} />
        <div className="rounded-2xl border border-black/5 bg-white/85 p-3 text-xs text-flow-mute">
          <p className="font-medium text-flow-ink">{t("community.channels.title")}</p>
          {activeChannel ? (
            <>
              <p className="mt-1 truncate">{activeChannel.name}</p>
              <p className="font-mono text-[10px]">{activeChannel.id}</p>
              {!activeChannel.postingEnabled ? (
                <p className="mt-1 text-[#a97b24]">{t("community.channels.readonly")}</p>
              ) : null}
            </>
          ) : (
            <p className="mt-1">{t("community.channels.empty")}</p>
          )}
        </div>
      </aside>

      <section className="min-w-0 space-y-4">
        <AnnouncementBanner
          announcements={announcements}
          readIds={readAnnIds}
          onOpen={openAnnouncement}
          onViewAll={() => setTab("announcements")}
        />
        {detail ? (
          <PostDetail
            post={detail.post}
            replies={detail.replies}
            loading={detail.loading}
            currentUser={user}
            onBack={() => navigate("/community")}
            onLike={(post) => void toggleLike(post)}
            onReply={submitReply}
            onDeleteReply={deleteReply}
            onEdit={openEditPost}
            onDelete={(post) => void deletePost(post)}
            onToggleVisibility={(post) => void toggleVisibility(post)}
            onAuthor={(post) => {
              if (post.author?.bfid) navigate(`/community/user/${post.author.bfid}`);
            }}
          />
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="text-base font-semibold text-flow-ink">
                  {activeChannel ? activeChannel.name : t("community.channels.title")}
                </h2>
                {activeChannel ? (
                  <span className="font-mono text-[11px] text-flow-mute">{activeChannel.id}</span>
                ) : null}
                {activeChannel && !activeChannel.postingEnabled ? (
                  <Badge tone="warn">{t("community.channels.readonly")}</Badge>
                ) : null}
              </div>
              <Button
                size="sm"
                disabled={!activeWritable}
                onClick={openNewPost}
                testId="community-new-post"
              >
                <Plus className="h-3.5 w-3.5" />
                {t("community.posts.newPost")}
              </Button>
            </div>

            {composerOpen ? (
              <PostComposer
                key={editingPost ? `edit-${editingPost.id}` : `new-${activeChannelId}`}
                channels={channels}
                currentUser={user as CommunityUser}
                initial={editingPost}
                defaultChannelId={activeChannelId}
                onCancel={() => {
                  setComposerOpen(false);
                  setEditingPost(null);
                }}
                onSubmit={savePost}
              />
            ) : null}

            {activePosts.length === 0 ? (
              <div className="rounded-2xl border border-dashed border-black/10 bg-white/70 p-8 text-center text-sm text-flow-mute">
                {t("community.posts.empty")}
              </div>
            ) : (
              <div className="space-y-4" data-testid="post-feed">
                {activePosts.map((post) => (
                  <PostCard
                    key={post.id}
                    post={post}
                    currentUserId={user?.userId}
                    onOpen={(item) => void openPost(item)}
                    onLike={(item) => void toggleLike(item)}
                    onEdit={openEditPost}
                    onDelete={(item) => void deletePost(item)}
                    onToggleVisibility={(item) => void toggleVisibility(item)}
                    onAuthor={(item) => {
                      if (item.author?.bfid) navigate(`/community/user/${item.author.bfid}`);
                    }}
                  />
                ))}
              </div>
            )}

            {activeChannelId && nextCursors[activeChannelId] ? (
              <div className="flex justify-center">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => void loadChannelPosts(activeChannelId, nextCursors[activeChannelId], true)}
                  testId="posts-load-more"
                >
                  {t("community.posts.loadMore")}
                </Button>
              </div>
            ) : null}
          </>
        )}
      </section>

      <aside className="space-y-4 lg:col-span-2 xl:col-span-1">
        <section className="rounded-2xl border border-black/5 bg-white/85 p-4 shadow-sm">
          <div className="flex items-center justify-between gap-2">
            <h3 className="text-sm font-semibold text-flow-ink">{t("community.announcements.title")}</h3>
            {unreadAnnouncements.length > 0 ? (
              <span className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-red-500 px-1 text-[10px] font-semibold text-white">
                {unreadAnnouncements.length > 99 ? "99+" : unreadAnnouncements.length}
              </span>
            ) : null}
          </div>
          {announcements.length === 0 ? (
            <p className="mt-2 text-xs text-flow-mute">{t("community.announcements.empty")}</p>
          ) : (
            <ul className="mt-2 space-y-2">
              {announcements.slice(0, 3).map((item) => (
                <li key={item.id}>
                  <button
                    type="button"
                    onClick={() => openAnnouncement(item.id)}
                    className="flex w-full items-center gap-2 text-left text-xs text-flow-ink hover:text-flow-teal"
                  >
                    {!readAnnIds.includes(item.id) ? <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-red-500" /> : null}
                    <span className="truncate">{item.title}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          {announcements.length > 0 ? (
            <button
              type="button"
              onClick={() => setTab("announcements")}
              className="mt-3 text-xs text-flow-teal hover:underline"
            >
              {t("community.announcements.title")}
            </button>
          ) : null}
        </section>

        {user ? (
          <section className="rounded-2xl border border-black/5 bg-white/85 p-4 shadow-sm">
            <button
              type="button"
              onClick={() => setTab("profile")}
              className="flex w-full items-center gap-3 text-left"
            >
              <CommunityAvatar url={user.avatarUrl} name={user.nickname} size={40} />
              <span className="min-w-0">
                <span className="block truncate text-sm font-medium text-flow-ink">{user.nickname}</span>
                <span className="block font-mono text-[11px] text-flow-mute">
                  {t("community.profile.bfid")} {user.bfid}
                </span>
              </span>
            </button>
            <div className="mt-3 flex gap-3 text-xs text-flow-mute">
              <span>
                {t("community.profile.followers")} {user.followerCount ?? 0}
              </span>
              <span>
                {t("community.profile.following")} {user.followingCount ?? 0}
              </span>
            </div>
          </section>
        ) : null}

        <div className="space-y-1 rounded-2xl border border-black/5 bg-white/85 p-3 text-[11px] text-flow-mute">
          {savedAt ? (
            <p data-testid="community-cached-at">
              {t("community.status.cachedAt")}: {formatBeijingTime(Math.floor(savedAt / 1000))}
            </p>
          ) : null}
          {statusText ? <p data-testid="community-ws-status">{statusText}</p> : null}
        </div>
      </aside>
    </div>
  );

  return (
    <AppShell>
      <PageHeader
        title={t("community.nav.title")}
        action={
          session ? (
            <div className="flex items-center gap-2">
              <button
                type="button"
                data-testid="community-user-chip"
                onClick={() => setTab("profile")}
                className="flex items-center gap-2 rounded-xl border border-black/10 bg-white px-2.5 py-1.5 text-left hover:bg-black/5"
              >
                <CommunityAvatar url={user?.avatarUrl} name={user?.nickname ?? ""} size={28} />
                <span className="hidden sm:block">
                  <span className="block max-w-[140px] truncate text-xs font-medium text-flow-ink">
                    {user?.nickname}
                  </span>
                  <span className="block font-mono text-[10px] text-flow-mute">
                    {t("community.profile.bfid")} {user?.bfid}
                  </span>
                </span>
              </button>
              {user?.accountType === "guest" ? (
                <Button variant="ghost" size="sm" onClick={() => setAuthOpen(true)} testId="community-open-auth">
                  {t("community.auth.loginTab")}
                </Button>
              ) : null}
              <Button variant="ghost" size="sm" onClick={() => void logout()} testId="community-logout">
                <LogOut className="h-3.5 w-3.5" />
                <span>{t("community.auth.logout")}</span>
              </Button>
            </div>
          ) : undefined
        }
      />

      <div className="mb-4 flex flex-wrap items-center gap-2 border-b border-black/5 pb-3">
        <div className="flex flex-wrap items-center gap-1.5" role="tablist">
          {tabs.map((item) => {
            const active = tab === item;
            const badge = session
              ? item === "announcements"
                ? unreadAnnouncements.length
                : item === "messages"
                  ? unreadCount
                  : 0
              : 0;
            return (
              <button
                key={item}
                type="button"
                role="tab"
                aria-selected={active}
                data-testid={`community-tab-${item}`}
                onClick={() => {
                  setTab(item);
                  if (item === "channels") setDetail(null);
                }}
                className={`inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-sm transition-colors ${
                  active ? "bg-flow-teal/12 font-medium text-flow-teal" : "text-flow-ink/75 hover:bg-black/5"
                }`}
              >
                {item === "messages" ? <Bell className="h-3.5 w-3.5" /> : null}
                {tabLabel(item)}
                {badge > 0 ? (
                  <span
                    data-testid={`community-tab-badge-${item}`}
                    className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-red-500 px-1 text-[10px] font-semibold leading-none text-white"
                  >
                    {formatUnreadCount(badge)}
                  </span>
                ) : null}
              </button>
            );
          })}
        </div>
        {refreshing ? (
          <span data-testid="community-refreshing" className="ml-1 inline-flex items-center gap-1 text-[11px] text-flow-mute">
            <RefreshCw className="h-3 w-3 animate-spin" />
            {t("community.status.refreshing")}
          </span>
        ) : null}
      </div>

      {offline && session ? (
        <div
          data-testid="community-offline"
          className="mb-4 rounded-xl border border-flow-amber/40 bg-flow-amber/12 px-4 py-2 text-xs text-[#8a631c]"
        >
          {t("community.status.offline")}
        </div>
      ) : null}

      {tab === "tickets" && showTickets ? (
        <TicketsPanel />
      ) : authOpen && showCommunity ? (
        <CommunityAuth onSession={(next) => { setAuthOpen(false); acceptSession(next); }} />
      ) : !session && showCommunity ? (
        <div className="rounded-2xl border border-black/5 bg-white/85 p-6 text-sm text-flow-mute">
          {t("community.auth.enteringGuest")}
        </div>
      ) : !showCommunity ? (
        <div className="rounded-2xl border border-black/5 bg-white/85 p-6 text-sm text-flow-mute">
          {t("community.nav.disabledText")}
        </div>
      ) : tab === "channels" ? (
        renderChannels()
      ) : tab === "announcements" ? (
        <AnnouncementList
          announcements={announcements}
          readIds={readAnnIds}
          onMarkRead={markAnnouncementRead}
          onOpen={openAnnouncement}
        />
      ) : tab === "messages" ? (
        <InboxPanel
          notifications={notifications}
          unreadCount={unreadCount}
          onRead={(id) => void markNotificationRead(id)}
          onReadAll={() => void markAllNotificationsRead()}
        />
      ) : tab === "profile" && user ? (
        <ProfilePanel
          key={user.userId}
          user={user}
          myPosts={myPosts}
          onUserUpdated={handleUserUpdated}
          onOpenPost={(post) => void openPost(post)}
        />
      ) : null}
      <AnnouncementModal
        announcement={announcements.find((item) => item.id === announcementModalId) ?? null}
        onClose={() => setAnnouncementModalId(null)}
      />
    </AppShell>
  );
}
