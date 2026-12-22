import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "@/i18n";
import { ToastProvider } from "@/components/ui/Toast";
import Community from "./Community";
import CommunityProfile from "./CommunityProfile";
import { readCache, readReadAnnouncements, readSession, writeCache, writeSession } from "@/lib/communityCache";
import type { RealtimeOptions } from "@/lib/communityRealtime";
import type {
  CommunityNotification,
  CommunityUser,
  PortalConfig,
  Post,
  UserProfileResponse,
} from "@/api/communityTypes";
import {
  makeAnnouncement,
  makeChannel,
  makeNotification,
  makePost,
  makeReply,
  makeUser,
} from "@/test/communityFixtures";

const apiMocks = vi.hoisted(() => ({
  config: vi.fn(),
  register: vi.fn(),
  login: vi.fn(),
  guest: vi.fn(),
  logout: vi.fn(),
  me: vi.fn(),
  updateMe: vi.fn(),
  uploadAvatar: vi.fn(),
  channels: vi.fn(),
  posts: vi.fn(),
  post: vi.fn(),
  createPost: vi.fn(),
  updatePost: vi.fn(),
  deletePost: vi.fn(),
  likePost: vi.fn(),
  replies: vi.fn(),
  createReply: vi.fn(),
  deleteReply: vi.fn(),
  uploadMedia: vi.fn(),
  user: vi.fn(),
  follow: vi.fn(),
  announcements: vi.fn(),
  sessionSave: vi.fn(),
  sessionLoad: vi.fn(),
  sessionClear: vi.fn(),
  notifications: vi.fn(),
  readNotifications: vi.fn(),
}));

const realtimeMock = vi.hoisted(() => ({ create: vi.fn() }));
const clientMocks = vi.hoisted(() => ({ health: vi.fn() }));

vi.mock("@/api/community", () => ({ communityApi: apiMocks }));
vi.mock("@/lib/communityRealtime", () => ({ createCommunityRealtime: realtimeMock.create }));
vi.mock("@/api/client", () => ({ api: { health: clientMocks.health } }));

const ENABLED: PortalConfig = {
  enabled: true,
  ticketsEnabled: true,
  communityEnabled: true,
  communityWsUrl: "/api/community/ws",
};

const ME = makeUser({
  userId: "u-me",
  bfid: 12345,
  nickname: "Me",
  bio: "old bio",
  followerCount: 7,
  followingCount: 3,
});
const OTHER = makeUser({ userId: "u-other", bfid: 54321, nickname: "Other" });
const GUEST = makeUser({ userId: "u-guest", bfid: 22222, nickname: "Guest22222", accountType: "guest" });
const NEW_USER = makeUser({ userId: "u-new", bfid: 33333, nickname: "Newbie" });

const GENERAL = makeChannel({ id: "ch-general", name: "General" });
const DEV = makeChannel({ id: "ch-dev", name: "Dev Talk", postingEnabled: false });

const OTHER_POST = makePost({
  id: "p1",
  title: "Public post",
  contentMarkdown: "Hello **world** [docs](https://example.com/docs)",
  authorUser: OTHER,
  createdAt: "2026-12-21T16:30:05Z",
  likeCount: 2,
});
const OWN_PUBLIC = makePost({
  id: "p-own",
  title: "Own public",
  contentMarkdown: "Own body",
  authorUser: ME,
  visibility: "public",
});
const OWN_PRIVATE = makePost({
  id: "p-private",
  title: "Own private",
  contentMarkdown: "Private body",
  authorUser: ME,
  visibility: "private",
});
const ANN = makeAnnouncement({ id: "ann-1", title: "Announcement one" });
const NOTIF = makeNotification({
  id: "n1",
  type: "ticket",
  payload: { title: "Developer replied" },
  read: false,
});

let realtimeOpts: RealtimeOptions | null = null;

function renderApp(initialPath = "/community") {
  return render(
    <LocaleProvider>
      <ToastProvider>
        <MemoryRouter initialEntries={[initialPath]}>
          <Routes>
            <Route path="/community" element={<Community />} />
            <Route path="/community/tickets" element={<Community initialTab="tickets" />} />
            <Route path="/community/user/:bfid" element={<CommunityProfile />} />
            <Route path="/community/post/:postId" element={<Community />} />
          </Routes>
        </MemoryRouter>
      </ToastProvider>
    </LocaleProvider>,
  );
}

function signIn(user: CommunityUser = ME, token = "tok-123") {
  writeSession({ token, user });
}

function defaultPosts(channelId: string) {
  if (channelId === "ch-general") return Promise.resolve({ posts: [OTHER_POST], nextCursor: "" });
  return Promise.resolve({ posts: [], nextCursor: "" });
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  localStorage.setItem("bf.locale", "zh-CN");
  window.confirm = vi.fn(() => true);
  realtimeOpts = null;
  realtimeMock.create.mockImplementation((opts: RealtimeOptions) => {
    realtimeOpts = opts;
    return {
      stop: vi.fn(),
      getStatus: () => "connected",
      getLastSeq: () => 0,
      reconnectNow: () => undefined,
    };
  });

  clientMocks.health.mockResolvedValue({ ok: true, version: "test", uptimeSec: 0 });

  apiMocks.config.mockResolvedValue(ENABLED);
  apiMocks.me.mockResolvedValue({ user: ME });
  apiMocks.channels.mockResolvedValue({ channels: [GENERAL, DEV] });
  apiMocks.posts.mockImplementation(defaultPosts);
  apiMocks.post.mockResolvedValue({ post: OTHER_POST, replies: [] });
  apiMocks.announcements.mockResolvedValue({ announcements: [] });
  apiMocks.sessionSave.mockResolvedValue({ ok: true });
  apiMocks.sessionLoad.mockResolvedValue({ hasSession: false });
  apiMocks.sessionClear.mockResolvedValue({ ok: true });
  apiMocks.notifications.mockResolvedValue({ notifications: [], unreadCount: 0 });
  apiMocks.readNotifications.mockResolvedValue({ unreadCount: 0 });
  apiMocks.logout.mockResolvedValue({ ok: true });
  apiMocks.login.mockResolvedValue({ token: "tok-login", user: ME });
  apiMocks.register.mockResolvedValue({ token: "tok-register", user: NEW_USER });
  apiMocks.guest.mockResolvedValue({ token: "tok-guest", user: GUEST });
  apiMocks.likePost.mockResolvedValue({ liked: true, likeCount: 1 });
  apiMocks.updatePost.mockResolvedValue({ post: OWN_PUBLIC });
  apiMocks.deletePost.mockResolvedValue({ ok: true });
  apiMocks.deleteReply.mockResolvedValue({ ok: true });
  apiMocks.uploadMedia.mockResolvedValue({ id: "img-1", url: "/media/img-1" });
});

describe("Community authentication", () => {
  it("logs in with username and password and stores the session", async () => {
    // No /me refresh here: the login response itself carries the user, and a
    // refresh would race the guest view the test starts from.
    apiMocks.me.mockRejectedValue(new Error("unauthorized"));
    apiMocks.sessionLoad.mockResolvedValue({ hasSession: true, token: "tok-guest", user: GUEST });
    renderApp();
    await screen.findByTestId("community-user-chip");
    fireEvent.click(await screen.findByTestId("community-open-auth"));
    fireEvent.change(await screen.findByTestId("auth-username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByTestId("auth-password"), { target: { value: "password123" } });
    fireEvent.click(screen.getByTestId("auth-submit"));
    await waitFor(() => expect(apiMocks.login).toHaveBeenCalledWith({ username: "alice", password: "password123" }));
    await waitFor(() => expect(readSession()?.token).toBe("tok-login"));
    const chip = await screen.findByTestId("community-user-chip");
    expect(chip).toHaveTextContent("Me");
    expect(chip).toHaveTextContent("12345");
  });

  it("registers a new account with nickname and enters the community", async () => {
    // No /me refresh here: the register response carries the new user.
    apiMocks.me.mockRejectedValue(new Error("unauthorized"));
    // A kept guest session completes the bootstrap in one microtask; an async
    // guest landing later would replace the view mid-typing.
    apiMocks.sessionLoad.mockResolvedValue({ hasSession: true, token: "tok-guest", user: GUEST });
    renderApp();
    await screen.findByTestId("community-user-chip");
    fireEvent.click(await screen.findByTestId("community-open-auth"));
    fireEvent.click(await screen.findByTestId("auth-tab-register"));
    // The tab switch re-renders the form, so wait for each field instead of
    // assuming it is already mounted.
    fireEvent.change(await screen.findByTestId("auth-username"), { target: { value: "newuser" } });
    fireEvent.change(await screen.findByTestId("auth-password"), { target: { value: "password123" } });
    fireEvent.change(await screen.findByTestId("auth-nickname"), { target: { value: "Newbie" } });
    fireEvent.click(screen.getByTestId("auth-submit"));
    await waitFor(() =>
      expect(apiMocks.register).toHaveBeenCalledWith({
        username: "newuser",
        password: "password123",
        nickname: "Newbie",
      }),
    );
    await waitFor(() => expect(readSession()?.token).toBe("tok-register"));
    const chip = await screen.findByTestId("community-user-chip");
    expect(chip).toHaveTextContent("Newbie");
    expect(chip).toHaveTextContent("33333");
  });

  it("starts a guest session with a fixed nickname and a read-only profile", async () => {
    apiMocks.me.mockResolvedValue({ user: GUEST });
    renderApp();
    await waitFor(() => expect(apiMocks.guest).toHaveBeenCalled());
    const chip = await screen.findByTestId("community-user-chip");
    expect(chip).toHaveTextContent("Guest22222");
    expect(chip).toHaveTextContent("22222");
    expect(readSession()?.user.accountType).toBe("guest");
    expect(readSession()?.user.nickname).toBe("Guest22222");

    fireEvent.click(screen.getByTestId("community-tab-profile"));
    const nickname = (await screen.findByTestId("profile-nickname")) as HTMLInputElement;
    expect(nickname).toBeDisabled();
    expect(nickname.value).toBe("Guest22222");
    expect(screen.getByTestId("profile-bio")).toBeDisabled();
    expect(screen.getByTestId("profile-guest-note")).toBeInTheDocument();
    expect(screen.queryByTestId("profile-avatar-input")).toBeNull();
    expect(screen.queryByTestId("profile-save")).toBeNull();
  });

  it("switches to a newly registered account after logout without keeping the old identity", async () => {
    signIn();
    apiMocks.me.mockResolvedValue({ user: NEW_USER });
    renderApp();
    await screen.findByTestId("community-user-chip");
    fireEvent.click(screen.getByTestId("community-logout"));
    await screen.findByTestId("auth-username");
    fireEvent.click(screen.getByTestId("auth-tab-register"));
    fireEvent.change(screen.getByTestId("auth-username"), { target: { value: "newuser" } });
    fireEvent.change(screen.getByTestId("auth-password"), { target: { value: "password123" } });
    fireEvent.change(screen.getByTestId("auth-nickname"), { target: { value: "Newbie" } });
    fireEvent.click(screen.getByTestId("auth-submit"));
    await waitFor(() => expect(readSession()?.user.bfid).toBe(NEW_USER.bfid));
    const chip = await screen.findByTestId("community-user-chip");
    expect(chip).toHaveTextContent("Newbie");
    expect(chip).toHaveTextContent("33333");
    expect(chip).not.toHaveTextContent("Me");
  });

  it("keeps announcement read state after the panel is remounted", async () => {
    apiMocks.announcements.mockResolvedValue({ announcements: [ANN] });
    signIn();
    const first = renderApp();
    const banner = await screen.findByTestId("announcement-banner");
    expect(banner).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("announcement-banner-open"));
    await waitFor(() => expect(screen.queryByTestId("announcement-banner")).toBeNull());
    first.unmount();

    renderApp();
    await screen.findByTestId("post-card-p1");
    await waitFor(() => expect(screen.queryByTestId("announcement-banner")).toBeNull());
    fireEvent.click(await screen.findByTestId("community-tab-announcements"));
    const item = await screen.findByTestId("announcement-ann-1");
    expect(within(item).queryByTestId("announcement-unread-ann-1")).toBeNull();
  });

  it("logs out, clears the session and removes the user's cache", async () => {
    signIn();
    writeCache("12345", "channels", [GENERAL]);
    renderApp();
    await screen.findByTestId("community-user-chip");
    fireEvent.click(screen.getByTestId("community-logout"));
    await waitFor(() => expect(readSession()).toBeNull());
    expect(apiMocks.logout).toHaveBeenCalled();
    expect(readCache("12345", "channels")).toBeNull();
    expect(await screen.findByTestId("auth-username")).toBeInTheDocument();
  });
});

describe("Community channels and posts", () => {
  it("shows channel names and ids, read-only marks and full Beijing time on posts", async () => {
    signIn();
    renderApp();
    const general = await screen.findByTestId("channel-ch-general");
    expect(general).toHaveTextContent("General");
    expect(general).toHaveTextContent("ch-general");
    const dev = screen.getByTestId("channel-ch-dev");
    expect(dev).toHaveTextContent("Dev Talk");
    expect(within(dev).getByTitle("只读")).toBeInTheDocument();

    const card = await screen.findByTestId("post-card-p1");
    expect(card).toHaveTextContent("Public post");
    expect(card).toHaveTextContent("Other");
    expect(card).toHaveTextContent("54321");
    expect(card).toHaveTextContent("2026-12-22 00:30:05");
    const link = within(card).getByRole("link", { name: "docs" });
    expect(link).toHaveAttribute("href", "https://example.com/docs");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("switches channels and loads the next page from the cursor", async () => {
    const pageTwo = makePost({ id: "p2", title: "Second page", authorUser: OTHER });
    const devPost = makePost({ id: "p-dev", title: "Dev post", authorUser: OTHER });
    apiMocks.posts.mockImplementation((channelId: string, cursor?: string) => {
      if (channelId === "ch-dev") return Promise.resolve({ posts: [devPost], nextCursor: "" });
      if (cursor === "cursor-2") return Promise.resolve({ posts: [pageTwo], nextCursor: "" });
      return Promise.resolve({ posts: [OTHER_POST], nextCursor: "cursor-2" });
    });
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p1");
    fireEvent.click(await screen.findByTestId("channel-ch-dev"));
    expect(await screen.findByTestId("post-card-p-dev")).toHaveTextContent("Dev post");
    expect(screen.queryByTestId("post-card-p1")).toBeNull();

    fireEvent.click(screen.getByTestId("channel-ch-general"));
    await screen.findByTestId("post-card-p1");
    fireEvent.click(await screen.findByTestId("posts-load-more"));
    expect(await screen.findByTestId("post-card-p2")).toHaveTextContent("Second page");
    expect(screen.getByTestId("post-card-p1")).toBeInTheDocument();
    expect(apiMocks.posts).toHaveBeenCalledWith("ch-general", "cursor-2", 100);
  });
});

describe("Community composer", () => {
  it("creates a private post with Markdown, a link and an uploaded image", async () => {
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p1");
    fireEvent.click(screen.getByTestId("community-new-post"));
    fireEvent.change(screen.getByTestId("composer-title"), { target: { value: "New post" } });
    const content = "Body **bold** [link](https://example.com/x)";
    fireEvent.change(screen.getByTestId("composer-content"), { target: { value: content } });
    fireEvent.change(screen.getByTestId("composer-visibility"), { target: { value: "private" } });

    const file = new File(["x"], "pic.png", { type: "image/png" });
    apiMocks.uploadMedia.mockResolvedValue({ id: "img-1", url: "/media/img-1" });
    fireEvent.change(screen.getByTestId("composer-image-input"), { target: { files: [file] } });
    await waitFor(() => expect(apiMocks.uploadMedia).toHaveBeenCalledWith(file));
    await screen.findByTestId("composer-remove-image-img-1");

    const created = makePost({
      id: "p-new",
      title: "New post",
      contentMarkdown: content,
      images: [{ id: "img-1", url: "/media/img-1" }],
      visibility: "private",
      authorUser: ME,
    });
    apiMocks.createPost.mockResolvedValue({ post: created });
    fireEvent.click(screen.getByTestId("composer-submit"));
    await waitFor(() =>
      expect(apiMocks.createPost).toHaveBeenCalledWith({
        channelId: "ch-general",
        title: "New post",
        contentMarkdown: content,
        imageIds: ["img-1"],
        visibility: "private",
      }),
    );
    const card = await screen.findByTestId("post-card-p-new");
    expect(card).toHaveTextContent("New post");
    expect(within(card).getByAltText("用户上传的图片")).toHaveAttribute("src", "/media/img-1");
    expect(within(card).getByRole("link", { name: "link" })).toHaveAttribute("href", "https://example.com/x");
    expect(screen.getByTestId("post-private-p-new")).toBeInTheDocument();
  });

  it("rejects video files, oversized images and more than four images", async () => {
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p1");
    fireEvent.click(screen.getByTestId("community-new-post"));
    const input = screen.getByTestId("composer-image-input");

    const video = new File(["v"], "clip.mp4", { type: "video/mp4" });
    fireEvent.change(input, { target: { files: [video] } });
    await waitFor(() =>
      expect(screen.getByTestId("composer-error")).toHaveTextContent("仅支持 PNG、JPEG 或 WebP 图片"),
    );

    const big = new File(["x"], "big.png", { type: "image/png" });
    Object.defineProperty(big, "size", { value: 4 * 1024 * 1024 + 1 });
    fireEvent.change(input, { target: { files: [big] } });
    await waitFor(() =>
      expect(screen.getByTestId("composer-error")).toHaveTextContent("图片大小不能超过 4MB"),
    );

    const many = Array.from({ length: 5 }, (_, index) =>
      new File(["x"], `pic-${index}.png`, { type: "image/png" }),
    );
    fireEvent.change(input, { target: { files: many } });
    await waitFor(() =>
      expect(screen.getByTestId("composer-error")).toHaveTextContent("最多上传 4 张图片"),
    );
    expect(apiMocks.uploadMedia).not.toHaveBeenCalled();
  });

  it("edits an own post and resubmits the same post id", async () => {
    apiMocks.posts.mockResolvedValue({ posts: [OWN_PUBLIC], nextCursor: "" });
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p-own");
    fireEvent.click(screen.getByTestId("post-edit-p-own"));
    expect((screen.getByTestId("composer-title") as HTMLInputElement).value).toBe("Own public");
    fireEvent.change(screen.getByTestId("composer-title"), { target: { value: "Edited title" } });
    apiMocks.updatePost.mockResolvedValue({
      post: { ...OWN_PUBLIC, title: "Edited title", editedAt: "2026-12-22T00:00:00Z" },
    });
    fireEvent.click(screen.getByTestId("composer-submit"));
    await waitFor(() => expect(apiMocks.updatePost).toHaveBeenCalledTimes(1));
    expect(apiMocks.updatePost.mock.calls[0][0]).toBe("p-own");
    expect(apiMocks.updatePost.mock.calls[0][1]).toMatchObject({
      title: "Edited title",
      contentMarkdown: "Own body",
      imageIds: [],
      visibility: "public",
    });
    expect(apiMocks.createPost).not.toHaveBeenCalled();
    const card = await screen.findByTestId("post-card-p-own");
    expect(card).toHaveTextContent("Edited title");
    expect(card).toHaveTextContent("已编辑");
    expect(screen.queryByTestId("composer")).toBeNull();
  });

  it("deletes an own post only after confirmation", async () => {
    apiMocks.posts.mockResolvedValue({ posts: [OWN_PUBLIC], nextCursor: "" });
    signIn();
    const view = renderApp();
    await screen.findByTestId("post-card-p-own");
    window.confirm = vi.fn(() => false);
    fireEvent.click(screen.getByTestId("post-delete-p-own"));
    expect(apiMocks.deletePost).not.toHaveBeenCalled();
    expect(screen.getByTestId("post-card-p-own")).toBeInTheDocument();

    window.confirm = vi.fn(() => true);
    fireEvent.click(screen.getByTestId("post-delete-p-own"));
    await waitFor(() => expect(apiMocks.deletePost).toHaveBeenCalledWith("p-own"));
    await waitFor(() => expect(screen.queryByTestId("post-card-p-own")).toBeNull());
    view.unmount();
  });

  it("toggles visibility between public and private", async () => {
    apiMocks.posts.mockResolvedValue({ posts: [OWN_PUBLIC], nextCursor: "" });
    apiMocks.updatePost.mockImplementation((_id: string, patch: { visibility?: "public" | "private" }) =>
      Promise.resolve({ post: { ...OWN_PUBLIC, ...(patch as object) } as Post }),
    );
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p-own");
    fireEvent.click(screen.getByTestId("post-visibility-p-own"));
    await waitFor(() => expect(apiMocks.updatePost).toHaveBeenCalledWith("p-own", { visibility: "private" }));
    await screen.findByTestId("post-private-p-own");

    fireEvent.click(screen.getByTestId("post-visibility-p-own"));
    await waitFor(() => expect(apiMocks.updatePost).toHaveBeenCalledWith("p-own", { visibility: "public" }));
    await waitFor(() => expect(screen.queryByTestId("post-private-p-own")).toBeNull());
  });

  it("likes and unlikes with server-confirmed counts", async () => {
    apiMocks.likePost.mockImplementation((_id: string, liked: boolean) =>
      Promise.resolve(liked ? { liked: false, likeCount: 2 } : { liked: true, likeCount: 3 }),
    );
    signIn();
    renderApp();
    const card = await screen.findByTestId("post-card-p1");
    const like = within(card).getByTestId("post-like-p1");
    expect(like).toHaveTextContent("2");
    fireEvent.click(like);
    await waitFor(() => expect(apiMocks.likePost).toHaveBeenCalledWith("p1", false));
    await waitFor(() => expect(like).toHaveTextContent("3"));
    expect(like).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(like);
    await waitFor(() => expect(apiMocks.likePost).toHaveBeenCalledWith("p1", true));
    await waitFor(() => expect(like).toHaveTextContent("2"));
    expect(like).toHaveAttribute("aria-pressed", "false");
  });
});

describe("Community post detail and replies", () => {
  it("shows replies and lets the author add and delete their own reply", async () => {
    apiMocks.post.mockResolvedValue({
      post: OTHER_POST,
      replies: [makeReply({ id: "r-other", authorUser: OTHER, content: "Existing reply" })],
    });
    const replyContent = "My reply [link](https://example.com/r)";
    apiMocks.createReply.mockResolvedValue({
      reply: makeReply({ id: "r-new", postId: "p1", authorUser: ME, content: replyContent }),
      replyCount: 2,
    });
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p1");
    fireEvent.click(screen.getByTestId("post-title-p1"));
    await screen.findByTestId("post-detail");
    const existing = await screen.findByTestId("reply-r-other");
    expect(existing).toHaveTextContent("Other");
    expect(existing).toHaveTextContent("54321");
    expect(existing).toHaveTextContent("2026-12-22 00:30:05");
    expect(existing).toHaveTextContent("Existing reply");
    expect(within(existing).queryByTestId("reply-delete-r-other")).toBeNull();

    fireEvent.change(screen.getByTestId("reply-input"), { target: { value: replyContent } });
    fireEvent.click(screen.getByTestId("reply-submit"));
    await waitFor(() => expect(apiMocks.createReply).toHaveBeenCalledWith("p1", replyContent));
    const mine = await screen.findByTestId("reply-r-new");
    expect(mine).toHaveTextContent("My reply");
    expect(mine).toHaveTextContent("link");
    const link = within(mine).getByRole("link", { name: "link" });
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");

    fireEvent.click(within(mine).getByTestId("reply-delete-r-new"));
    await waitFor(() => expect(apiMocks.deleteReply).toHaveBeenCalledWith("p1", "r-new"));
    await waitFor(() => expect(screen.queryByTestId("reply-r-new")).toBeNull());
  });
});

describe("Community profile, user page and announcements", () => {
  it("shows follower counts, BFID, own public and private posts and saves profile edits", async () => {
    apiMocks.posts.mockImplementation((channelId: string) =>
      Promise.resolve({
        posts: channelId === "ch-general" ? [OWN_PUBLIC, OWN_PRIVATE, OTHER_POST] : [],
        nextCursor: "",
      }),
    );
    apiMocks.updateMe.mockResolvedValue({
      user: { ...ME, nickname: "Renamed", bio: "New bio" },
    });
    signIn();
    renderApp();
    await screen.findByTestId("community-user-chip");
    fireEvent.click(screen.getByTestId("community-tab-profile"));
    const posts = await screen.findByTestId("profile-posts");
    expect(await within(posts).findByTestId("profile-post-p-own")).toBeInTheDocument();
    expect(within(posts).getByTestId("profile-post-p-private")).toBeInTheDocument();
    expect(screen.getByTestId("profile-post-visibility-p-private")).toHaveTextContent("私密");
    expect(screen.getByTestId("profile-followers")).toHaveTextContent("7");
    expect(screen.getByTestId("profile-following")).toHaveTextContent("3");
    expect(screen.getAllByText(/BFID 12345/).length).toBeGreaterThan(0);

    fireEvent.change(screen.getByTestId("profile-nickname"), { target: { value: "Renamed" } });
    fireEvent.change(screen.getByTestId("profile-bio"), { target: { value: "New bio" } });
    fireEvent.click(screen.getByTestId("profile-save"));
    await waitFor(() => expect(apiMocks.updateMe).toHaveBeenCalledWith({ nickname: "Renamed", bio: "New bio" }));
    expect(await screen.findByTestId("profile-notice")).toHaveTextContent("资料已保存");
    expect(readSession()?.user.nickname).toBe("Renamed");
    expect(screen.getByTestId("community-user-chip")).toHaveTextContent("Renamed");
  });

  it("validates avatar type and size, previews locally and uploads the chosen file", async () => {
    signIn();
    renderApp();
    await screen.findByTestId("community-user-chip");
    fireEvent.click(screen.getByTestId("community-tab-profile"));
    const input = await screen.findByTestId("profile-avatar-input");

    const gif = new File(["g"], "a.gif", { type: "image/gif" });
    fireEvent.change(input, { target: { files: [gif] } });
    await waitFor(() =>
      expect(screen.getByTestId("profile-error")).toHaveTextContent("仅支持 PNG、JPEG 或 WebP 头像"),
    );

    const big = new File(["x"], "big.png", { type: "image/png" });
    Object.defineProperty(big, "size", { value: 2 * 1024 * 1024 + 1 });
    fireEvent.change(input, { target: { files: [big] } });
    await waitFor(() =>
      expect(screen.getByTestId("profile-error")).toHaveTextContent("头像大小不能超过 2MB"),
    );
    expect(apiMocks.uploadAvatar).not.toHaveBeenCalled();

    const png = new File(["png"], "avatar.png", { type: "image/png" });
    apiMocks.uploadAvatar.mockResolvedValue({ user: { ...ME, avatarUrl: "/media/avatar-1" } });
    fireEvent.change(input, { target: { files: [png] } });
    // Selecting a file uploads immediately; no second save click is needed.
    await waitFor(() => expect(apiMocks.uploadAvatar).toHaveBeenCalledWith(png));
    expect(await screen.findByTestId("profile-notice")).toHaveTextContent("头像已更新");
    expect(readSession()?.user.avatarUrl).toBe("/media/avatar-1");
  });

  it("shows only public posts on a user page and toggles follow", async () => {
    const publicByOther = makePost({
      id: "u-public",
      title: "Public by other",
      authorUser: OTHER,
    });
    const privateByOther = makePost({
      id: "u-private",
      title: "Private by other",
      authorUser: OTHER,
      visibility: "private",
    });
    const profile: UserProfileResponse = {
      user: { ...OTHER, bio: "Other bio", followerCount: 4, followingCount: 1 },
      posts: [publicByOther, privateByOther],
      isFollowing: false,
      followerCount: 4,
      followingCount: 1,
      isMe: false,
    };
    apiMocks.user.mockResolvedValue(profile);
    apiMocks.follow
      .mockResolvedValueOnce({ following: true, followerCount: 5 })
      .mockResolvedValueOnce({ following: false, followerCount: 4 });
    signIn();
    renderApp("/community/user/54321");
    const card = await screen.findByTestId("user-profile");
    expect(card).toHaveTextContent("Other");
    expect(card).toHaveTextContent("54321");
    expect(card).toHaveTextContent("Other bio");
    expect(screen.getByText("Public by other")).toBeInTheDocument();
    expect(screen.queryByText("Private by other")).toBeNull();
    expect(screen.getByTestId("user-profile-followers")).toHaveTextContent("4");

    fireEvent.click(screen.getByTestId("user-follow"));
    await waitFor(() => expect(apiMocks.follow).toHaveBeenCalledWith("54321", false));
    await waitFor(() => expect(screen.getByTestId("user-follow")).toHaveTextContent("取消关注"));
    expect(screen.getByTestId("user-profile-followers")).toHaveTextContent("5");

    fireEvent.click(screen.getByTestId("user-follow"));
    await waitFor(() => expect(apiMocks.follow).toHaveBeenCalledWith("54321", true));
    await waitFor(() => expect(screen.getByTestId("user-follow")).not.toHaveTextContent("取消关注"));
    expect(screen.getByTestId("user-profile-followers")).toHaveTextContent("4");
  });

  it("shows the announcement banner, local unread dot and marks announcements read", async () => {
    apiMocks.announcements.mockResolvedValue({ announcements: [ANN] });
    signIn();
    renderApp();
    expect(await screen.findByTestId("announcement-banner")).toHaveTextContent("Announcement one");

    fireEvent.click(screen.getByTestId("community-tab-announcements"));
    const item = await screen.findByTestId("announcement-ann-1");
    expect(screen.getByTestId("announcement-unread-ann-1")).toBeInTheDocument();
    fireEvent.click(within(item).getAllByRole("button")[0]);
    await waitFor(() => expect(screen.queryByTestId("announcement-unread-ann-1")).toBeNull());
    expect(readReadAnnouncements("12345")).toContain("ann-1");

    fireEvent.click(screen.getByTestId("community-tab-channels"));
    await waitFor(() => expect(screen.queryByTestId("announcement-banner")).toBeNull());
  });

  it("lists notifications, updates the unread badge and marks them read", async () => {
    const notifications: CommunityNotification[] = [
      makeNotification({ id: "n1", type: "ticket.reply", payload: { content: "Ticket reply ready" } }),
      makeNotification({ id: "n2", type: "reply.created", payload: { content: "Someone replied" } }),
      makeNotification({ id: "n3", type: "post.liked", payload: { by: { nickname: "Liker" } } }),
      makeNotification({ id: "n4", type: "follow.created", payload: { follower: { nickname: "Follower" } } }),
      makeNotification({ id: "n5", type: "post.created", payload: { title: "Followed author posted" } }),
      makeNotification({ id: "n6", type: "announcement.published", payload: { title: "Notice" } }),
    ];
    apiMocks.notifications.mockResolvedValue({ notifications, unreadCount: 6 });
    apiMocks.readNotifications.mockImplementation((input: { ids?: string[]; all?: boolean }) =>
      Promise.resolve({ unreadCount: input.all ? 0 : 5 }),
    );
    signIn();
    renderApp();
    expect(await screen.findByTestId("community-tab-badge-messages")).toHaveTextContent("6");
    fireEvent.click(screen.getByTestId("community-tab-messages"));
    await screen.findByTestId("inbox-panel");
    expect(screen.getByText("工单回复")).toBeInTheDocument();
    expect(screen.getByText("Ticket reply ready")).toBeInTheDocument();
    expect(screen.getByText("Someone replied")).toBeInTheDocument();
    expect(screen.getByText("点赞 · Liker")).toBeInTheDocument();
    expect(screen.getByText("关注 · Follower")).toBeInTheDocument();
    expect(screen.getByText("Followed author posted")).toBeInTheDocument();
    expect(screen.getByText("关注动态")).toBeInTheDocument();
    expect(screen.getByText("Notice")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("notification-item-n1"));
    await waitFor(() => expect(apiMocks.readNotifications).toHaveBeenCalledWith({ ids: ["n1"] }));
    await waitFor(() => expect(screen.getByTestId("community-tab-badge-messages")).toHaveTextContent("5"));

    fireEvent.click(screen.getByTestId("notifications-mark-all"));
    await waitFor(() => expect(apiMocks.readNotifications).toHaveBeenCalledWith({ all: true }));
    await waitFor(() => expect(screen.queryByTestId("community-tab-badge-messages")).toBeNull());
  });
});

describe("Community cache and realtime", () => {
  it("renders cached content first, isolates users and shows the offline notice", async () => {
    const cachedChannel = makeChannel({ id: "ch-cached", name: "Cached Channel" });
    const cachedPost = makePost({ id: "p-cache", title: "Cached post", authorUser: OTHER });
    const otherChannel = makeChannel({ id: "ch-other", name: "Other user channel" });
    const otherPost = makePost({ id: "p-other", title: "Other user cached post" });
    signIn();
    writeCache("12345", "channels", [cachedChannel]);
    writeCache("12345", "postsByChannel", { "ch-cached": [cachedPost] });
    writeCache("54321", "channels", [otherChannel]);
    writeCache("54321", "postsByChannel", { "ch-other": [otherPost] });

    apiMocks.channels.mockRejectedValue(new Error("offline"));
    apiMocks.posts.mockRejectedValue(new Error("offline"));
    apiMocks.announcements.mockRejectedValue(new Error("offline"));
    apiMocks.notifications.mockRejectedValue(new Error("offline"));

    renderApp();
    expect(await screen.findByTestId("post-card-p-cache")).toHaveTextContent("Cached post");
    expect(await screen.findByTestId("channel-ch-cached")).toHaveTextContent("Cached Channel");
    expect(screen.queryByTestId("channel-ch-other")).toBeNull();
    expect(screen.queryByText("Other user cached post")).toBeNull();
    expect(await screen.findByTestId("community-offline")).toHaveTextContent("离线，正在展示缓存内容");
  });

  it("opens a post detail from cached content and replies when the network is down", async () => {
    signIn();
    writeCache("12345", "postsByChannel", { "ch-general": [OTHER_POST] });
    writeCache("12345", "post:p1", {
      post: OTHER_POST,
      replies: [makeReply({ id: "r-cache", authorUser: OTHER, content: "Cached reply" })],
    });
    apiMocks.post.mockRejectedValue(new Error("offline"));
    renderApp();
    await screen.findByTestId("post-card-p1");
    fireEvent.click(screen.getByTestId("post-title-p1"));
    await screen.findByTestId("post-detail");
    expect(await screen.findByTestId("reply-r-cache")).toHaveTextContent("Cached reply");
    expect(screen.getByTestId("post-detail")).toHaveTextContent("Public post");
  });

  it("shows cached posts immediately while a background refresh is pending", async () => {
    signIn();
    writeCache("12345", "channels", [makeChannel({ id: "ch-cached", name: "Cached Channel" })]);
    writeCache("12345", "postsByChannel", {
      "ch-cached": [makePost({ id: "p-cache", title: "Cached post", authorUser: OTHER })],
    });
    const pending = () => new Promise<never>(() => undefined);
    apiMocks.channels.mockImplementation(pending);
    apiMocks.posts.mockImplementation(pending);
    apiMocks.announcements.mockImplementation(pending);
    apiMocks.notifications.mockImplementation(pending);

    renderApp();
    expect(await screen.findByTestId("post-card-p-cache")).toHaveTextContent("Cached post");
    expect(screen.getByTestId("community-refreshing")).toBeInTheDocument();
  });

  it("applies WebSocket events to the feed, details, announcements and notifications", async () => {
    signIn();
    renderApp();
    await screen.findByTestId("post-card-p1");
    await waitFor(() => expect(realtimeMock.create).toHaveBeenCalled());
    expect(realtimeOpts?.url).toBe(ENABLED.communityWsUrl);
    expect(realtimeOpts?.token).toBe("tok-123");

    act(() => realtimeOpts?.onStatus?.("polling"));
    expect(screen.getByTestId("community-ws-status")).toHaveTextContent("轮询模式");

    const wsPost = makePost({ id: "p-ws", title: "From websocket", authorUser: OTHER });
    act(() => {
      realtimeOpts?.onEvent({ type: "post.created", seq: 1, data: wsPost });
    });
    expect(await screen.findByTestId("post-card-p-ws")).toHaveTextContent("From websocket");

    act(() => {
      realtimeOpts?.onEvent({ type: "post.updated", seq: 2, data: { ...wsPost, title: "Updated via ws" } });
    });
    await waitFor(() =>
      expect(screen.getByTestId("post-card-p-ws")).toHaveTextContent("Updated via ws"),
    );

    act(() => {
      realtimeOpts?.onEvent({ type: "post.deleted", seq: 3, data: { id: "p-ws" } });
    });
    await waitFor(() => expect(screen.queryByTestId("post-card-p-ws")).toBeNull());

    apiMocks.announcements.mockResolvedValue({ announcements: [ANN] });
    act(() => {
      realtimeOpts?.onEvent({ type: "announcement.published", seq: 4, data: { id: "ann-1" } });
    });
    expect(await screen.findByTestId("announcement-banner")).toHaveTextContent("Announcement one");

    apiMocks.notifications.mockResolvedValue({ notifications: [NOTIF], unreadCount: 7 });
    act(() => {
      realtimeOpts?.onEvent({ type: "notification.created", seq: 5, data: { id: "n1" } });
    });
    await waitFor(() => expect(screen.getByTestId("community-tab-badge-messages")).toHaveTextContent("7"));

    fireEvent.click(screen.getByTestId("post-title-p1"));
    await screen.findByTestId("post-detail");
    act(() => {
      realtimeOpts?.onEvent({
        type: "reply.created",
        seq: 6,
        data: {
          reply: makeReply({ id: "r-ws", postId: "p1", authorUser: OTHER, content: "Live reply" }),
          postId: "p1",
          replyCount: 1,
        },
      });
    });
    expect(await screen.findByTestId("reply-r-ws")).toHaveTextContent("Live reply");
    act(() => {
      realtimeOpts?.onEvent({
        type: "post.liked",
        seq: 7,
        data: { postId: "p1", likeCount: 9, liked: true, userId: OTHER.userId },
      });
    });
    await waitFor(() => expect(screen.getByTestId("post-like-p1")).toHaveTextContent("9"));
    // Someone else's like must not flip our own liked state.
    expect(screen.getByTestId("post-like-p1")).toHaveAttribute("aria-pressed", "false");
  });
});
