import type {
  Announcement,
  Channel,
  CommunityNotification,
  CommunityUser,
  CreatePostInput,
  Post,
  Reply,
  UpdatePostInput,
  UserProfileResponse,
  Visibility,
} from "./communityTypes";
import { fetchPortalConfig, portalRequest } from "./portal";

export type AuthReply = { token: string; user: CommunityUser };

export type PostsPage = { posts: Post[]; nextCursor?: string };

type NotificationsReply = { notifications: CommunityNotification[]; unreadCount: number };

export const communityApi = {
  config: (force = false) => fetchPortalConfig(force),

  // Daemon-resident identity so presence stays online with the browser closed.
  sessionSave: (token: string, user: CommunityUser) =>
    portalRequest<{ ok: boolean }>("POST", "/api/community/session", { token, user }),
  sessionLoad: () =>
    portalRequest<{ hasSession: boolean; token?: string; user?: CommunityUser }>("GET", "/api/community/session"),
  sessionClear: () => portalRequest<{ ok: boolean }>("DELETE", "/api/community/session"),

  register: (input: { username: string; password: string; nickname: string }) =>
    portalRequest<AuthReply>("POST", "/api/community/auth/register", input, { token: null }),
  login: (input: { username: string; password: string }) =>
    portalRequest<AuthReply>("POST", "/api/community/auth/login", input, { token: null }),
  guest: () => portalRequest<AuthReply>("POST", "/api/community/auth/guest", {}, { token: null }),
  logout: () => portalRequest<{ ok: boolean }>("POST", "/api/community/auth/logout", {}),

  me: () => portalRequest<{ user: CommunityUser }>("GET", "/api/community/me"),
  updateMe: (patch: { nickname?: string; bio?: string }) =>
    portalRequest<{ user: CommunityUser }>("PATCH", "/api/community/me", patch),
  uploadAvatar: (file: File) => {
    const form = new FormData();
    form.append("file", file);
    return portalRequest<{ user: CommunityUser }>("POST", "/api/community/me/avatar", form);
  },

  channels: () => portalRequest<{ channels: Channel[] }>("GET", "/api/community/channels"),
  posts: (channelId: string, cursor?: string, limit = 100) => {
    const query = `limit=${limit}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`;
    return portalRequest<PostsPage>(
      "GET",
      `/api/community/channels/${encodeURIComponent(channelId)}/posts?${query}`,
    );
  },
  post: (id: string) =>
    portalRequest<{ post: Post; replies: Reply[] }>("GET", `/api/community/posts/${encodeURIComponent(id)}`),
  createPost: (input: CreatePostInput) =>
    portalRequest<{ post: Post }>("POST", "/api/community/posts", input),
  updatePost: (id: string, patch: UpdatePostInput) =>
    portalRequest<{ post: Post }>("PATCH", `/api/community/posts/${encodeURIComponent(id)}`, patch),
  deletePost: (id: string) =>
    portalRequest<{ ok: boolean }>("DELETE", `/api/community/posts/${encodeURIComponent(id)}`),
  likePost: (id: string, liked: boolean) =>
    portalRequest<{ liked: boolean; likeCount: number }>(
      liked ? "DELETE" : "POST",
      `/api/community/posts/${encodeURIComponent(id)}/like`,
    ),

  replies: (postId: string) =>
    portalRequest<{ replies: Reply[] }>("GET", `/api/community/posts/${encodeURIComponent(postId)}/replies`),
  createReply: (postId: string, content: string, id?: string) =>
    portalRequest<{ reply: Reply; replyCount: number }>(
      "POST",
      `/api/community/posts/${encodeURIComponent(postId)}/replies`,
      id ? { id, content } : { content },
    ),
  deleteReply: (postId: string, replyId: string) =>
    portalRequest<{ ok: boolean }>(
      "DELETE",
      `/api/community/posts/${encodeURIComponent(postId)}/replies/${encodeURIComponent(replyId)}`,
    ),

  uploadMedia: (file: File) => {
    const form = new FormData();
    form.append("file", file);
    return portalRequest<{ id: string; url: string }>("POST", "/api/community/media", form);
  },

  user: (bfid: string | number) =>
    portalRequest<UserProfileResponse>("GET", `/api/community/users/${encodeURIComponent(String(bfid))}`),
  follow: (bfid: string | number, following: boolean) =>
    portalRequest<{ following: boolean; followerCount: number }>(
      following ? "DELETE" : "POST",
      `/api/community/users/${encodeURIComponent(String(bfid))}/follow`,
    ),

  announcements: (limit = 100) =>
    portalRequest<{ announcements: Announcement[] }>("GET", `/api/community/announcements?limit=${limit}`),
  notifications: (limit = 100) =>
    portalRequest<NotificationsReply>("GET", `/api/community/notifications?limit=${limit}`),
  readNotifications: (input: { ids?: string[]; all?: boolean }) =>
    portalRequest<{ unreadCount: number }>("POST", "/api/community/notifications/read", input),
  telemetry: (snapshot: {
    qqVersion: string;
    online: boolean;
    memoryMB: number;
    cpuPercent: number;
    os: string;
    instances: number;
  }) => portalRequest<{ ok: boolean; os: string }>("POST", "/api/community/telemetry", snapshot),
};

export type { Visibility };
