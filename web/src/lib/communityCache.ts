import type { CommunityUser, Post, Visibility } from "@/api/communityTypes";

// Local persistence for the community module. Every entry is keyed by user so
// switching accounts on one browser never leaks cached content.

export type CommunitySession = { token: string; user: CommunityUser };

export type PostDraft = {
  channelId: string;
  title: string;
  contentMarkdown: string;
  visibility: Visibility;
  imageIds?: string[];
  updatedAt?: number;
};

export type TicketIndexEntry = {
  id: string;
  title: string;
  category: string;
  status: string;
  createdAt: number;
  updatedAt: number;
};

const SESSION_KEY = "bf.community.session";
const CACHE_PREFIX = "bf.community.cache.";
const DRAFT_PREFIX = "bf.community.draft.";
const READ_ANN_PREFIX = "bf.community.readAnn.";
const READ_NOTIF_PREFIX = "bf.community.readNotif.";
const TICKET_INDEX_KEY = "bf.tickets.index";

function safeGet(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeSet(key: string, value: string): void {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Storage full or blocked: cache is best-effort by design.
  }
}

function safeRemove(key: string): void {
  try {
    localStorage.removeItem(key);
  } catch {
    // Ignore blocked storage.
  }
}

function readJson<T>(key: string): T | null {
  const raw = safeGet(key);
  if (!raw) return null;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

function writeJson(key: string, value: unknown): void {
  try {
    safeSet(key, JSON.stringify(value));
  } catch {
    // Ignore non-serializable cache writes.
  }
}

function clearByPrefix(prefix: string): void {
  try {
    const keys: string[] = [];
    for (let i = 0; i < localStorage.length; i += 1) {
      const key = localStorage.key(i);
      if (key && key.startsWith(prefix)) keys.push(key);
    }
    keys.forEach((key) => localStorage.removeItem(key));
  } catch {
    // Ignore blocked storage.
  }
}

export function readSession(): CommunitySession | null {
  const value = readJson<CommunitySession>(SESSION_KEY);
  if (!value || typeof value.token !== "string" || !value.token) return null;
  if (!value.user || typeof value.user !== "object") return null;
  return value;
}

export function writeSession(session: CommunitySession): void {
  writeJson(SESSION_KEY, session);
}

export function updateSessionUser(user: CommunityUser): void {
  const current = readSession();
  if (current) writeSession({ ...current, user });
}

export function clearSession(): void {
  safeRemove(SESSION_KEY);
}

export function userCacheKey(user: Pick<CommunityUser, "bfid" | "userId"> | null | undefined): string {
  if (!user) return "";
  return String(user.bfid || user.userId || "");
}

export function readCache<T>(userKey: string, slice: string): T | null {
  if (!userKey) return null;
  const all = readJson<Record<string, unknown>>(CACHE_PREFIX + userKey);
  if (!all) return null;
  const value = all[slice];
  return value === undefined ? null : (value as T);
}

export function writeCache(userKey: string, slice: string, value: unknown): void {
  if (!userKey) return;
  const all = readJson<Record<string, unknown>>(CACHE_PREFIX + userKey) ?? {};
  all[slice] = value;
  all.savedAt = Date.now();
  writeJson(CACHE_PREFIX + userKey, all);
}

export function readCacheSavedAt(userKey: string): number | null {
  if (!userKey) return null;
  const all = readJson<{ savedAt?: number }>(CACHE_PREFIX + userKey);
  return typeof all?.savedAt === "number" ? all.savedAt : null;
}

export function clearUserCache(userKey: string): void {
  if (!userKey) return;
  safeRemove(CACHE_PREFIX + userKey);
  clearByPrefix(DRAFT_PREFIX + userKey + ".");
  clearByPrefix(READ_ANN_PREFIX + userKey);
  safeRemove(READ_NOTIF_PREFIX + userKey);
}

export function readDraft(userKey: string, draftId: string): PostDraft | null {
  if (!userKey) return null;
  const draft = readJson<PostDraft>(DRAFT_PREFIX + userKey + "." + draftId);
  if (!draft || typeof draft.title !== "string" || typeof draft.contentMarkdown !== "string") return null;
  return draft;
}

export function writeDraft(userKey: string, draftId: string, draft: PostDraft): void {
  if (!userKey) return;
  writeJson(DRAFT_PREFIX + userKey + "." + draftId, { ...draft, updatedAt: Date.now() });
}

export function clearDraft(userKey: string, draftId: string): void {
  if (!userKey) return;
  safeRemove(DRAFT_PREFIX + userKey + "." + draftId);
}

export function readReadAnnouncements(userKey: string): string[] {
  if (!userKey) return [];
  const list = readJson<unknown>(READ_ANN_PREFIX + userKey);
  return Array.isArray(list) ? list.filter((item): item is string => typeof item === "string") : [];
}

export function markAnnouncementReadLocal(userKey: string, id: string): string[] {
  const current = readReadAnnouncements(userKey);
  if (current.includes(id)) return current;
  const next = [...current, id];
  writeJson(READ_ANN_PREFIX + userKey, next);
  return next;
}

export function readTicketIndex(): TicketIndexEntry[] {
  const list = readJson<unknown>(TICKET_INDEX_KEY);
  if (!Array.isArray(list)) return [];
  return list.filter((item): item is TicketIndexEntry => {
    if (!item || typeof item !== "object") return false;
    const row = item as Partial<TicketIndexEntry>;
    return typeof row.id === "string" && typeof row.title === "string";
  });
}

export function upsertTicketIndex(entry: Omit<TicketIndexEntry, "updatedAt"> & { updatedAt?: number }): TicketIndexEntry[] {
  const now = Date.now();
  const next = [
    { ...entry, updatedAt: entry.updatedAt ?? now },
    ...readTicketIndex().filter((item) => item.id !== entry.id),
  ].sort((a, b) => b.updatedAt - a.updatedAt);
  writeJson(TICKET_INDEX_KEY, next);
  return next;
}

export function clearTicketIndex(): void {
  safeRemove(TICKET_INDEX_KEY);
}

// Feed cache keyed by channel id. Stored as one slice so one write keeps all
// channel pages coherent.
export type FeedCache = Record<string, Post[]>;


export function readReadNotifications(userKey: string): string[] {
  if (!userKey) return [];
  const list = readJson<unknown>(READ_NOTIF_PREFIX + userKey);
  return Array.isArray(list) ? list.filter((item): item is string => typeof item === "string") : [];
}

// Read receipts are kept locally so a restart never resurrects a notification
// the user already opened, even if the server write failed while offline.
export function markNotificationsReadLocal(userKey: string, ids: string[]): string[] {
  if (!userKey) return [];
  const current = readReadNotifications(userKey);
  const merged = new Set(current);
  ids.forEach((id) => {
    if (id) merged.add(id);
  });
  const next = Array.from(merged).slice(-5000);
  writeJson(READ_NOTIF_PREFIX + userKey, next);
  return next;
}
