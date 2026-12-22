// Shapes shared by the portal config, community API and ticket module.
// This file is community-only and can be removed with the community feature.

export type TimeValue = number | string;

export type AccountType = "registered" | "guest";
export type Visibility = "public" | "private";
export type TicketCategory = "bug" | "suggestion" | "compatibility" | "other";
export type TicketStatus = "open" | "replied" | "closed" | string;

export type PortalConfig = {
  enabled: boolean;
  ticketsEnabled: boolean;
  communityEnabled: boolean;
  communityWsUrl: string;
};

export type UserSummary = {
  userId: string;
  bfid: number;
  nickname: string;
  avatarUrl: string;
  accountType: AccountType;
  role: "user" | "admin";
};

export type CommunityUser = UserSummary & {
  username?: string;
  bio: string;
  followerCount: number;
  followingCount: number;
  createdAt: TimeValue;
};

export type Channel = {
  id: string;
  name: string;
  description: string;
  sortOrder: number;
  postingEnabled: boolean;
  isAnnouncement: boolean;
};

export type PostImage = {
  id: string;
  url: string;
};

export type Post = {
  id: string;
  channelId: string;
  title: string;
  contentMarkdown: string;
  images: PostImage[];
  visibility: Visibility;
  author: UserSummary;
  likeCount: number;
  likedByMe: boolean;
  replyCount: number;
  createdAt: TimeValue;
  editedAt?: TimeValue;
  pinned: boolean;
};

export type Reply = {
  id: string;
  postId: string;
  author: UserSummary;
  content: string;
  createdAt: TimeValue;
  editedAt?: TimeValue;
};

export type Announcement = {
  id: string;
  title: string;
  contentMarkdown: string;
  versionTag: string;
  pinned: boolean;
  createdAt: TimeValue;
};

export type CommunityNotification = {
  id: string;
  type: string;
  payload: Record<string, unknown>;
  read: boolean;
  createdAt: TimeValue;
};

export type UserProfileResponse = {
  user: CommunityUser;
  posts: Post[];
  isFollowing: boolean;
  followerCount: number;
  followingCount: number;
  isMe: boolean;
};

export type CreatePostInput = {
  id?: string;
  channelId: string;
  title: string;
  contentMarkdown: string;
  imageIds?: string[];
  visibility?: Visibility;
};

export type UpdatePostInput = {
  title?: string;
  contentMarkdown?: string;
  imageIds?: string[];
  visibility?: Visibility;
};

export type TicketReply = {
  id: string;
  author: string;
  bfid?: number;
  content: string;
  created_at: TimeValue;
};

export type Ticket = {
  id: string;
  category: string;
  title: string;
  content: string;
  diagnostics?: unknown;
  status: TicketStatus;
  created_at: TimeValue;
  updated_at?: TimeValue;
  replies?: TicketReply[];
};

export type TicketSubmitInput = {
  id: string;
  category: TicketCategory;
  title: string;
  content: string;
  contact?: string;
  diagnostics?: unknown;
  app_version: string;
  os: string;
};

export type TicketSubmitReply = {
  id: string;
  created: boolean;
  duplicate: boolean;
  status: TicketStatus;
  created_at: TimeValue;
};
