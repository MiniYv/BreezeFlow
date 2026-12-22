import { beforeEach, describe, expect, it } from "vitest";
import { makeUser } from "@/test/communityFixtures";
import {
  clearDraft,
  clearSession,
  clearTicketIndex,
  clearUserCache,
  markAnnouncementReadLocal,
  readCache,
  readDraft,
  readReadAnnouncements,
  readSession,
  readTicketIndex,
  updateSessionUser,
  upsertTicketIndex,
  userCacheKey,
  writeCache,
  writeDraft,
  writeSession,
} from "./communityCache";

const ME = makeUser({ userId: "u-me", bfid: 12345, nickname: "Me" });
const OTHER = makeUser({ userId: "u-other", bfid: 54321, nickname: "Other" });

beforeEach(() => {
  localStorage.clear();
  clearTicketIndex();
});

describe("communityCache session", () => {
  it("stores, updates and clears the session", () => {
    expect(readSession()).toBeNull();
    writeSession({ token: "tok-1", user: ME });
    expect(readSession()?.token).toBe("tok-1");
    expect(readSession()?.user.nickname).toBe("Me");
    updateSessionUser({ ...ME, nickname: "Renamed", avatarUrl: "/media/a.png" });
    expect(readSession()?.user.nickname).toBe("Renamed");
    expect(readSession()?.token).toBe("tok-1");
    clearSession();
    expect(readSession()).toBeNull();
  });

  it("ignores corrupted session data", () => {
    localStorage.setItem("bf.community.session", "{broken");
    expect(readSession()).toBeNull();
  });
});

describe("communityCache per-user isolation", () => {
  it("keeps caches separate by user key", () => {
    const keyMe = userCacheKey(ME);
    const keyOther = userCacheKey(OTHER);
    expect(keyMe).toBe("12345");
    writeCache(keyMe, "channels", [{ id: "ch-general" }]);
    writeCache(keyOther, "channels", [{ id: "ch-other" }]);
    expect(readCache<{ id: string }[]>(keyMe, "channels")?.[0].id).toBe("ch-general");
    expect(readCache<{ id: string }[]>(keyOther, "channels")?.[0].id).toBe("ch-other");
    clearUserCache(keyMe);
    expect(readCache(keyMe, "channels")).toBeNull();
    expect(readCache<{ id: string }[]>(keyOther, "channels")?.[0].id).toBe("ch-other");
  });

  it("clears drafts and read announcements with the user cache only", () => {
    writeDraft("12345", "new", {
      channelId: "ch-general",
      title: "draft",
      contentMarkdown: "body",
      visibility: "public",
    });
    markAnnouncementReadLocal("12345", "ann-1");
    markAnnouncementReadLocal("54321", "ann-2");
    clearUserCache("12345");
    expect(readDraft("12345", "new")).toBeNull();
    expect(readReadAnnouncements("12345")).toEqual([]);
    expect(readReadAnnouncements("54321")).toEqual(["ann-2"]);
  });
});

describe("communityCache drafts and read announcements", () => {
  it("round-trips drafts and clears them", () => {
    expect(readDraft("12345", "new")).toBeNull();
    writeDraft("12345", "new", {
      channelId: "ch-general",
      title: "Title",
      contentMarkdown: "Body",
      visibility: "private",
      imageIds: ["img-1"],
    });
    const draft = readDraft("12345", "new");
    expect(draft?.title).toBe("Title");
    expect(draft?.visibility).toBe("private");
    expect(draft?.imageIds).toEqual(["img-1"]);
    expect(typeof draft?.updatedAt).toBe("number");
    clearDraft("12345", "new");
    expect(readDraft("12345", "new")).toBeNull();
  });

  it("deduplicates read announcement ids", () => {
    expect(readReadAnnouncements("12345")).toEqual([]);
    expect(markAnnouncementReadLocal("12345", "ann-1")).toEqual(["ann-1"]);
    expect(markAnnouncementReadLocal("12345", "ann-1")).toEqual(["ann-1"]);
    expect(markAnnouncementReadLocal("12345", "ann-2")).toEqual(["ann-1", "ann-2"]);
  });
});

describe("communityCache ticket index", () => {
  it("upserts entries, deduplicates by id and sorts newest first", () => {
    upsertTicketIndex({ id: "a".repeat(32), title: "Old", category: "bug", status: "open", createdAt: 1, updatedAt: 10 });
    upsertTicketIndex({ id: "b".repeat(32), title: "New", category: "bug", status: "open", createdAt: 2, updatedAt: 20 });
    upsertTicketIndex({ id: "a".repeat(32), title: "Updated", category: "bug", status: "replied", createdAt: 1, updatedAt: 30 });
    const index = readTicketIndex();
    expect(index).toHaveLength(2);
    expect(index[0].id).toBe("a".repeat(32));
    expect(index[0].title).toBe("Updated");
    expect(index[0].status).toBe("replied");
    expect(index[1].title).toBe("New");
  });

  it("tolerates corrupted index data", () => {
    localStorage.setItem("bf.tickets.index", "not-json");
    expect(readTicketIndex()).toEqual([]);
  });
});
