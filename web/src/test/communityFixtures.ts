import type {
  Announcement,
  Channel,
  CommunityNotification,
  CommunityUser,
  Post,
  Reply,
  UserSummary,
} from "@/api/communityTypes";

// Shared fixtures for community and ticket tests. Values are intentionally fake.

export function makeUser(over: Partial<CommunityUser> = {}): CommunityUser {
  return {
    userId: "u-default",
    bfid: 12345,
    nickname: "Tester",
    avatarUrl: "",
    accountType: "registered",
    role: "user",
    bio: "",
    followerCount: 0,
    followingCount: 0,
    createdAt: "2026-12-01T00:00:00Z",
    ...over,
  };
}

export function summaryOf(user: CommunityUser): UserSummary {
  return {
    userId: user.userId,
    bfid: user.bfid,
    nickname: user.nickname,
    avatarUrl: user.avatarUrl,
    accountType: user.accountType,
    role: user.role,
  };
}

export function makeChannel(over: Partial<Channel> = {}): Channel {
  return {
    id: "ch-general",
    name: "General",
    description: "",
    sortOrder: 1,
    postingEnabled: true,
    isAnnouncement: false,
    ...over,
  };
}

export function makePost(over: Partial<Post> & { authorUser?: CommunityUser } = {}): Post {
  const { authorUser, author: authorOverride, ...rest } = over;
  const author =
    authorOverride ??
    summaryOf(authorUser ?? makeUser({ userId: "u-author", bfid: 54321, nickname: "Author" }));
  return {
    id: "p1",
    channelId: "ch-general",
    title: "Post title",
    contentMarkdown: "Post body",
    images: [],
    visibility: "public",
    likeCount: 0,
    likedByMe: false,
    replyCount: 0,
    createdAt: "2026-12-21T16:30:05Z",
    pinned: false,
    ...rest,
    author,
  };
}

export function makeReply(over: Partial<Reply> & { authorUser?: CommunityUser } = {}): Reply {
  const { authorUser, author: authorOverride, ...rest } = over;
  const author =
    authorOverride ??
    summaryOf(authorUser ?? makeUser({ userId: "u-replier", bfid: 22222, nickname: "Replier" }));
  return {
    id: "r1",
    postId: "p1",
    content: "Reply body",
    createdAt: "2026-12-21T16:30:05Z",
    ...rest,
    author,
  };
}

export function makeAnnouncement(over: Partial<Announcement> = {}): Announcement {
  return {
    id: "ann-1",
    title: "Announcement title",
    contentMarkdown: "Announcement body",
    versionTag: "v0.5.0",
    pinned: false,
    createdAt: "2026-12-21T16:30:05Z",
    ...over,
  };
}

export function makeNotification(over: Partial<CommunityNotification> = {}): CommunityNotification {
  return {
    id: "n1",
    type: "announcement",
    payload: { title: "Notification title" },
    read: false,
    createdAt: "2026-12-21T16:30:05Z",
    ...over,
  };
}
