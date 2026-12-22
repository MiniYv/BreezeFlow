import type {
  ActionEnvelope,
  EventFilterKind,
  EventFilterState,
  RegistryAccount,
  InjectResult,
  InstanceView,
  LogEntry,
  LoginReply,
  NetworkSettings,
  NtpStatus,
  PermissionAction,
  PermissionBindings,
  PermissionGroup,
  QQScan,
  ServerSpec,
  ServerView,
  StateView,
  SystemStat,
  TotpOk,
  TotpRecovery,
  TotpSetup,
  TotpStatus,
} from "./types";

export type PermissionSnapshot = {
  group: PermissionGroup;
  bindings: PermissionBindings;
};

export class ApiError extends Error {
  readonly status: number;
  readonly detail?: string;
  readonly totpRequired: boolean;

  constructor(status: number, message: string, detail?: string, totpRequired = false) {
    super(message);
    this.status = status;
    this.detail = detail;
    this.totpRequired = totpRequired;
  }
}

let csrfToken = "";

// After a successful login the session doubles as the CSRF token, so the same
// value is stored for write requests.
export function setCsrfToken(token: string): void {
  csrfToken = token;
}

// The session cookie is readable (not HttpOnly by design for the panel), and its
// value doubles as the CSRF token on write requests.
function getSessionCookie(): string {
  const match = document.cookie.match(/(?:^|;\s*)obrt_session=([^;]+)/);
  return match ? match[1] : "";
}

function headers(extra?: Record<string, string>): Record<string, string> {
  const base: Record<string, string> = { "content-type": "application/json" };
  // The in-memory copy is lost on page reload, so the cookie is the fallback.
  const csrf = csrfToken || getSessionCookie();
  if (csrf) base["x-obrt-token"] = csrf;
  return extra ? { ...base, ...extra } : base;
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: headers(),
    body: body === undefined ? undefined : JSON.stringify(body),
  });

  if (res.status === 204) return undefined as T;

  const text = await res.text();
  let parsed: unknown = undefined;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = undefined;
    }
  }

  if (!res.ok) {
    const payload = parsed as { error?: string; detail?: string; totpRequired?: boolean } | undefined;
    throw new ApiError(
      res.status,
      payload?.error ?? res.statusText,
      payload?.detail,
      payload?.totpRequired === true,
    );
  }
  return parsed as T;
}

export const api = {
  health: () => request<{ ok: boolean; version: string; uptimeSec: number }>("GET", "/api/health"),

  login: (token: string, totp?: string) =>
    request<LoginReply>("POST", "/api/login", totp ? { token, totp } : { token }).then((reply) => {
      if (reply.ok) setCsrfToken(getSessionCookie());
      return reply;
    }),
  logout: () => request<void>("POST", "/api/logout"),

  state: () => request<StateView>("GET", "/api/state"),
  system: () => request<SystemStat>("GET", "/api/system"),
  instances: () => request<{ instances: InstanceView[] }>("GET", "/api/instances"),
  patchInstance: (id: string, patch: Record<string, unknown>) =>
    request<InstanceView>("PATCH", `/api/instances/${encodeURIComponent(id)}`, patch),
  restartInstance: (id: string) =>
    request<void>("POST", `/api/instances/${encodeURIComponent(id)}/restart`),
  deleteInstance: (id: string) =>
    request<void>("DELETE", `/api/instances/${encodeURIComponent(id)}`),

  logs: (id: string, level: string, limit: number, after?: number) =>
    request<{ logs: LogEntry[] }>(
      "GET",
      `/api/instances/${encodeURIComponent(id)}/logs?level=${encodeURIComponent(level)}&limit=${limit}${after ? `&after=${after}` : ""}`,
    ),
  logLevel: () => request<{ level: string }>("GET", "/api/logs/level"),
  setLogLevel: (level: string) => request<{ level: string }>("POST", "/api/logs/level", { level }),

  actionNames: (id: string) =>
    request<{ actions: string[]; docs?: import("./actionDoc").ActionDoc[] }>(
      "GET",
      `/api/instances/${encodeURIComponent(id)}/actions`,
    ),
  runAction: (id: string, payload: unknown) =>
    request<ActionEnvelope>("POST", `/api/instances/${encodeURIComponent(id)}/action`, payload),

  servers: (id: string) =>
    request<{ servers: ServerView[] }>("GET", `/api/instances/${encodeURIComponent(id)}/servers`),
  createServer: (id: string, spec: Partial<ServerSpec>) =>
    request<{ servers: ServerView[] }>(
      "POST",
      `/api/instances/${encodeURIComponent(id)}/servers`,
      spec,
    ),
  updateServer: (id: string, sid: string, spec: Partial<ServerSpec>) =>
    request<{ servers: ServerView[] }>(
      "PATCH",
      `/api/instances/${encodeURIComponent(id)}/servers/${encodeURIComponent(sid)}`,
      spec,
    ),
  deleteServer: (id: string, sid: string) =>
    request<{ servers: ServerView[] }>(
      "DELETE",
      `/api/instances/${encodeURIComponent(id)}/servers/${encodeURIComponent(sid)}`,
    ),

  scan: () => request<QQScan>("GET", "/api/qq/scan"),
  inject: (pid: number, launch: boolean, instance?: string) =>
    request<InjectResult>("POST", "/api/qq/inject", { pid, launch, instance }),
  detach: () => request<void>("POST", "/api/qq/detach"),

  token: () => request<{ permanent: boolean; preview: string }>("GET", "/api/settings/token"),
  setToken: (token: string) =>
    request<{ permanent: boolean; preview: string }>("POST", "/api/settings/token", { token }),
  mcp: () => request<{ enabled: boolean; permissionGroupId: string }>("GET", "/api/settings/mcp"),
  setMCP: (enabled: boolean) =>
    request<{ enabled: boolean; permissionGroupId: string }>("POST", "/api/settings/mcp", { enabled }),
  mcpToken: () => request<{ configured: boolean; preview: string }>("GET", "/api/settings/mcp-token"),
  setMCPToken: (token: string) =>
    request<{ configured: boolean; preview: string }>("POST", "/api/settings/mcp-token", { token }),

  totpStatus: () => request<TotpStatus>("GET", "/api/security/totp"),
  totpSetup: () => request<TotpSetup>("POST", "/api/security/totp/setup"),
  totpEnable: (code: string) => request<TotpOk>("POST", "/api/security/totp/enable", { code }),
  totpDisable: (code: string) => request<TotpOk>("POST", "/api/security/totp/disable", { code }),
  totpRecovery: (code: string) =>
    request<TotpRecovery>("POST", "/api/security/totp/recovery", { code }),

  networkSettings: () => request<NetworkSettings>("GET", "/api/settings/network"),
  setNetwork: (host: string, port: number) =>
    request<NetworkSettings>("POST", "/api/settings/network", { host, port }),
  ntpStatus: () => request<NtpStatus>("GET", "/api/settings/ntp"),
  setNtp: (server: string) => request<NtpStatus>("POST", "/api/settings/ntp", { server }),

  permissionActions: () =>
    request<{ actions: PermissionAction[] }>("GET", "/api/permissions/actions"),
  permissionGroups: () =>
    request<{ groups: PermissionGroup[]; bindings: PermissionBindings }>(
      "GET",
      "/api/permissions/groups",
    ),
  permissionGroup: (id: string) =>
    request<{ group: PermissionGroup }>(
      "GET",
      `/api/permissions/groups/${encodeURIComponent(id)}`,
    ),
  createPermissionGroup: (name: string, description: string, protocol: "onebot" | "mcp" = "onebot") =>
    request<PermissionSnapshot>("POST", "/api/permissions/groups", { name, description, protocol }),
  updatePermissionGroup: (id: string, group: PermissionGroup) =>
    request<PermissionSnapshot>(
      "PATCH",
      `/api/permissions/groups/${encodeURIComponent(id)}`,
      group,
    ),
  deletePermissionGroup: (id: string, force = false) =>
    request<{ ok: boolean; bindings: PermissionBindings }>(
      "DELETE",
      `/api/permissions/groups/${encodeURIComponent(id)}${force ? "?force=true" : ""}`,
    ),
  eventFilter: () => request<EventFilterState>("GET", "/api/event-filter"),
  setEventFilter: (patch: { enabled?: boolean; mode?: string }) =>
    request<EventFilterState>("PUT", "/api/event-filter", patch),
  addEventFilterEntries: (kind: EventFilterKind, raw: string, account = 0) =>
    request<{ added: number[]; skipped: number[]; invalid: string[]; filter: EventFilterState }>(
      "POST",
      "/api/event-filter/entries",
      { kind, raw, account },
    ),
  renameEventFilterEntry: (kind: EventFilterKind, uin: number, name: string, account = 0) =>
    request<EventFilterState>(
      "PATCH",
      `/api/event-filter/entries/${kind}/${uin}?account=${account}`,
      { name },
    ),
  deleteEventFilterEntry: (kind: EventFilterKind, uin: number, account = 0) =>
    request<EventFilterState>("DELETE", `/api/event-filter/entries/${kind}/${uin}?account=${account}`),
  refreshEventFilter: (kind?: EventFilterKind, uin?: number) =>
    request<{ refreshed: number; failed: number; filter: EventFilterState }>(
      "POST",
      "/api/event-filter/refresh",
      { kind, uin },
    ),
  registryAccounts: () =>
    request<{ accounts: RegistryAccount[] }>("GET", "/api/registry/accounts"),
  addRegistryAccount: (uin: number, nickname: string, profileDir?: string) =>
    request<{ account: RegistryAccount }>("POST", "/api/registry/accounts", {
      uin,
      nickname,
      profileDir: profileDir ?? "",
    }),
  setRegistryAutoInject: (uin: number, autoInject: boolean) =>
    request<{ account: RegistryAccount }>(
      "PATCH",
      `/api/registry/accounts/${uin}`,
      { autoInject },
    ),
  setMCPPermissionGroup: (permissionGroupId: string) =>
    request<{ enabled: boolean; permissionGroupId: string }>("POST", "/api/settings/mcp", {
      permissionGroupId,
    }),
};
