import type {
  ActionEnvelope,
  InjectResult,
  InstanceView,
  LogEntry,
  LoginReply,
  QQScan,
  ServerSpec,
  ServerView,
  StateView,
  SystemStat,
} from "./types";

export class ApiError extends Error {
  readonly status: number;
  readonly detail?: string;

  constructor(status: number, message: string, detail?: string) {
    super(message);
    this.status = status;
    this.detail = detail;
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
    const payload = parsed as { error?: string; detail?: string } | undefined;
    throw new ApiError(res.status, payload?.error ?? res.statusText, payload?.detail);
  }
  return parsed as T;
}

export const api = {
  health: () => request<{ ok: boolean; version: string; uptimeSec: number }>("GET", "/api/health"),

  login: (token: string) =>
    request<LoginReply>("POST", "/api/login", { token }).then((reply) => {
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
  inject: (pid: number, launch: boolean) =>
    request<InjectResult>("POST", "/api/qq/inject", { pid, launch }),
  detach: () => request<void>("POST", "/api/qq/detach"),

  token: () => request<{ permanent: boolean; preview: string }>("GET", "/api/settings/token"),
  setToken: (token: string) =>
    request<{ permanent: boolean; preview: string }>("POST", "/api/settings/token", { token }),
  mcp: () => request<{ enabled: boolean }>("GET", "/api/settings/mcp"),
  setMCP: (enabled: boolean) =>
    request<{ enabled: boolean }>("POST", "/api/settings/mcp", { enabled }),
  mcpToken: () => request<{ configured: boolean; preview: string }>("GET", "/api/settings/mcp-token"),
  setMCPToken: (token: string) =>
    request<{ configured: boolean; preview: string }>("POST", "/api/settings/mcp-token", { token }),
};
