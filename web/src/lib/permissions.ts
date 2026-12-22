import type {
  ActionPermission,
  ConcurrencyLimit,
  PermissionAction,
  PermissionGroup,
  RateLimit,
  RateLimitOverride,
  ServerSpec,
  ServerView,
} from "@/api/types";

// Shared permission defaults and validation, used by both permission pages.

export const RATE_WINDOWS = ["1m", "1h", "1d"] as const;
export type RateWindow = (typeof RATE_WINDOWS)[number];

export const RATE_RANGES: Record<RateWindow, { min: number; max: number; step: number }> = {
  "1m": { min: 5, max: 60, step: 1 },
  "1h": { min: 300, max: 3600, step: 60 },
  "1d": { min: 7200, max: 86400, step: 1440 },
};

const WINDOW_SECONDS: Record<RateWindow, number> = { "1m": 60, "1h": 3600, "1d": 86400 };
export const DEFAULT_WINDOW: RateWindow = "1m";

export type ConcurrencyBounds = { min: number; max: number; fallback: number };
export const ENDPOINT_CONCURRENCY: ConcurrencyBounds = { min: 1, max: 4, fallback: 2 };
export const INSTANCE_CONCURRENCY: ConcurrencyBounds = { min: 1, max: 8, fallback: 4 };
export const SERVER_CONCURRENCY: ConcurrencyBounds = ENDPOINT_CONCURRENCY;
export const CONCURRENCY_WAIT_MS = 2000;

export const DEFAULT_SERVER_RATE: RateLimit = { count: 30, window: "1m" };
export const DEFAULT_GROUP_LIMIT: RateLimit = { count: 30, window: "1m" };

export const LOCKED_ACTIONS = [
  "get_login_info",
  "get_status",
  "get_version_info",
  "can_send_image",
  "can_send_record",
  "bf_list_actions",
  "bf_api_type",
] as const;

export function isRateWindow(value: string): value is RateWindow {
  return value === "1m" || value === "1h" || value === "1d";
}

export function rateRange(window: string) {
  return RATE_RANGES[isRateWindow(window) ? window : DEFAULT_WINDOW];
}

export function clampInt(value: number, min: number, max: number, fallback: number): number {
  if (!Number.isFinite(value)) return fallback;
  return Math.min(max, Math.max(min, Math.round(value)));
}

export function clampRate(limit: RateLimit | null | undefined): RateLimit {
  const window: RateWindow = limit && isRateWindow(limit.window) ? limit.window : DEFAULT_WINDOW;
  const range = RATE_RANGES[window];
  const fallback = clampInt(DEFAULT_GROUP_LIMIT.count * (WINDOW_SECONDS[window] / 60), range.min, range.max, range.min);
  const raw = limit && Number.isFinite(limit.count) ? limit.count : fallback;
  const aligned = Math.round((raw - range.min) / range.step) * range.step + range.min;
  return { count: clampInt(aligned, range.min, range.max, range.min), window };
}

export function switchRateWindow(limit: RateLimit, next: RateWindow): RateLimit {
  const current = clampRate(limit);
  const range = RATE_RANGES[next];
  const perMinute = (current.count * 60) / WINDOW_SECONDS[current.window as RateWindow];
  const raw = perMinute * (WINDOW_SECONDS[next] / 60);
  const aligned = Math.round((raw - range.min) / range.step) * range.step + range.min;
  return { count: clampInt(aligned, range.min, range.max, range.min), window: next };
}

// An action absent from a group is denied and shown unchecked.
export function defaultActionPermission(defaultLimit: RateLimit): ActionPermission {
  return { enabled: false, inheritLimit: true, limitEnabled: true, limit: clampRate(defaultLimit) };
}

export function actionPermissionOf(group: PermissionGroup, action: PermissionAction): ActionPermission {
  return group.actions?.[action.name] ?? defaultActionPermission(group.defaultLimit);
}

export function isLockedAction(action: PermissionAction): boolean {
  return action.locked || (LOCKED_ACTIONS as readonly string[]).includes(action.name);
}

export function hasEnabledSelectable(group: PermissionGroup, actions: PermissionAction[]): boolean {
  return actions.some((action) => !isLockedAction(action) && actionPermissionOf(group, action).enabled);
}

export function effectiveActionLimit(
  group: PermissionGroup,
  action: PermissionAction,
): RateLimit | null {
  if (isLockedAction(action)) return null;
  const entry = actionPermissionOf(group, action);
  if (!entry.limitEnabled) return null;
  if (entry.inheritLimit) return group.defaultLimitEnabled ? group.defaultLimit : null;
  return entry.limit;
}

export function normalizeConcurrency(
  value: ConcurrencyLimit | null | undefined,
  bounds: ConcurrencyBounds,
): ConcurrencyLimit {
  return {
    enabled: value ? value.enabled : true,
    max: clampInt(value?.max ?? bounds.fallback, bounds.min, bounds.max, bounds.fallback),
  };
}

export function cloneGroup(group: PermissionGroup): PermissionGroup {
  return JSON.parse(JSON.stringify(group)) as PermissionGroup;
}

// Server form state keeps override intent separate from the wire fields.
// The wire shape keeps the override in one object; the form keeps `enabled`
// separate so a capsule can switch between inherit, unlimited and custom.
export type ServerFormState = Omit<ServerSpec, "rateLimit" | "concurrency"> & {
  permissionGroupId: string;
  rateOverrideOn: boolean;
  rateLimitEnabled: boolean;
  rateLimit: RateLimit;
  concurrencyOverrideOn: boolean;
  concurrencyEnabled: boolean;
  concurrencyMax: number;
};

// Action frames may carry base64 media; keep new servers at the same ceiling
// as the runtime defaults so large media does not close the connection.
export const DEFAULT_SERVER_MAX_PAYLOAD = 128 * 1024 * 1024;
export const DEFAULT_SERVER_MAX_BODY = 128 * 1024 * 1024;

export function blankServerForm(idSuffixPort: number): ServerFormState {
  return {
    id: "",
    kind: "http",
    role: "Universal",
    name: "",
    host: "127.0.0.1",
    port: idSuffixPort,
    path: "/",
    token: "",
    suffix: "",
    enabled: false,
    target: "",
    retrySecond: 0,
    messageFormat: "array",
    protocol: "11",
    report: false,
    reportUrl: "",
    maxPayload: DEFAULT_SERVER_MAX_PAYLOAD,
    maxBody: DEFAULT_SERVER_MAX_BODY,
    permissionGroupId: "default",
    instanceId: "",
    rateOverrideOn: false,
    rateLimitEnabled: true,
    rateLimit: clampRate(DEFAULT_SERVER_RATE),
    concurrencyOverrideOn: false,
    concurrencyEnabled: true,
    concurrencyMax: ENDPOINT_CONCURRENCY.fallback,
  };
}

export function serverFormFromView(view: ServerView): ServerFormState {
  const merged: ServerFormState = {
    ...view,
    permissionGroupId: view.permissionGroupId || "default",
    instanceId: view.instanceId || "",
    rateOverrideOn: Boolean(view.rateLimit),
    rateLimitEnabled: view.rateLimit ? view.rateLimit.enabled : true,
    rateLimit: clampRate(view.rateLimit ?? DEFAULT_SERVER_RATE),
    concurrencyOverrideOn: Boolean(view.concurrency),
    concurrencyEnabled: view.concurrency ? view.concurrency.enabled : true,
    concurrencyMax: normalizeConcurrency(view.concurrency, SERVER_CONCURRENCY).max,
  };
  return merged;
}

// Wire mapping: absent override inherits the group; disabled override means unlimited.
export function serverSpecFromForm(form: ServerFormState): Partial<ServerSpec> {
  const {
    rateOverrideOn,
    rateLimitEnabled,
    rateLimit,
    concurrencyOverrideOn,
    concurrencyEnabled,
    concurrencyMax,
    ...spec
  } = form;
  const rateLimitWire: RateLimitOverride | null = rateOverrideOn
    ? { enabled: rateLimitEnabled, ...clampRate(rateLimit) }
    : null;
  const concurrencyWire: ConcurrencyLimit | null = concurrencyOverrideOn
    ? {
        enabled: concurrencyEnabled,
        max: clampInt(concurrencyMax, SERVER_CONCURRENCY.min, SERVER_CONCURRENCY.max, SERVER_CONCURRENCY.fallback),
      }
    : null;
  return {
    ...spec,
    permissionGroupId: spec.permissionGroupId || "default",
    instanceId: spec.instanceId ?? "",
    rateLimit: rateLimitWire,
    concurrency: concurrencyWire,
  };
}

export function rateLabel(limit: RateLimit | null, t: (path: string) => string): string {
  if (!limit) return t("permissions.editor.unlimited");
  const window = isRateWindow(limit.window) ? limit.window : DEFAULT_WINDOW;
  const key =
    window === "1m"
      ? "permissions.rate.perMinute"
      : window === "1h"
        ? "permissions.rate.perHour"
        : "permissions.rate.perDay";
  return t(key).replace("{count}", String(limit.count));
}

// Language packs use {count} and {max} as the placeholder name; t() does a plain
// dot-path lookup, so substitution has to happen here.
export function withCountSuffix(text: string, count: number): string {
  return text.replace(/\{(count|max)\}/g, String(count));
}

export const DEFAULT_PAGE_SIZE = 12;

export type PageSlot = number | "ellipsis";

// pageWindow returns the page numbers to render: first, last and one neighbour
// on each side of the current page, with gaps collapsed into an ellipsis.
export function pageWindow(current: number, total: number): PageSlot[] {
  if (total <= 0) return [];
  const cur = Math.min(Math.max(1, current), total);
  const wanted = new Set<number>([1, total, cur - 1, cur, cur + 1]);
  const pages = [...wanted].filter((p) => p >= 1 && p <= total).sort((a, b) => a - b);
  const out: PageSlot[] = [];
  for (let i = 0; i < pages.length; i += 1) {
    if (i > 0 && pages[i] - pages[i - 1] > 1) out.push("ellipsis");
    out.push(pages[i]);
  }
  return out;
}

// pageSlice returns one page of items; page is clamped into range.
export function pageSlice<T>(items: T[], page: number, size: number): T[] {
  const totalPages = Math.max(1, Math.ceil(items.length / size));
  const cur = Math.min(Math.max(1, page), totalPages);
  const start = (cur - 1) * size;
  return items.slice(start, start + size);
}
