import type { PortalConfig } from "./communityTypes";
import { readSession } from "@/lib/communityCache";

// Thin client for the obrtd portal proxy. Panel session/CSRF headers match the
// rest of the panel; the community bearer token is optional per request.

export const DISABLED_PORTAL_CONFIG: PortalConfig = {
  enabled: false,
  ticketsEnabled: false,
  communityEnabled: false,
  communityWsUrl: "",
};

export class PortalError extends Error {
  readonly status: number;
  readonly detail?: string;

  constructor(status: number, message: string, detail?: string) {
    super(message);
    this.name = "PortalError";
    this.status = status;
    this.detail = detail;
  }
}

const STATUS_MESSAGES: Record<number, string> = {
  400: "The request is invalid. Please check the input.",
  401: "Please sign in again.",
  403: "You do not have permission to do this.",
  404: "The requested item was not found.",
  409: "This item already exists.",
  413: "The file or content is too large.",
  429: "Too many requests. Please try again later.",
  500: "Server returned an error. Please retry later.",
  502: "Server returned an error. Please retry later.",
  503: "Server returned an error. Please retry later.",
  504: "Server returned an error. Please retry later.",
};

export const PORTAL_ERRORS = {
  network: "Please check your network connection.",
  fallback: "Request failed. Please try again.",
} as const;

function readCsrf(): string {
  try {
    const match = document.cookie.match(/(?:^|;\s*)obrt_session=([^;]+)/);
    return match ? match[1] : "";
  } catch {
    return "";
  }
}

function mapStatus(status: number, serverError?: string): string {
  // The portal contract already returns English errors; keep them when ASCII so
  // specific messages survive, otherwise fall back to the status mapping.
  if (serverError && /^[\x20-\x7E]{1,300}$/.test(serverError)) return serverError;
  if (status >= 500) return STATUS_MESSAGES[500];
  return STATUS_MESSAGES[status] ?? PORTAL_ERRORS.fallback;
}

export type PortalRequestOptions = {
  // null forces an unauthenticated request (login/register).
  token?: string | null;
};

export async function portalRequest<T>(
  method: string,
  path: string,
  body?: unknown,
  options: PortalRequestOptions = {},
): Promise<T> {
  const headers: Record<string, string> = {};
  const csrf = readCsrf();
  if (csrf) headers["x-obrt-token"] = csrf;
  const token = options.token !== undefined ? options.token : readSession()?.token;
  // The obrtd proxy only forwards this dedicated header, never Authorization.
  if (token) headers["x-community-token"] = token;
  let requestBody: BodyInit | undefined;
  if (typeof FormData !== "undefined" && body instanceof FormData) {
    requestBody = body;
  } else if (body !== undefined) {
    headers["content-type"] = "application/json";
    requestBody = JSON.stringify(body);
  }

  let res: Response;
  try {
    res = await fetch(path, {
      method,
      credentials: "same-origin",
      headers,
      body: requestBody,
    });
  } catch {
    throw new PortalError(0, PORTAL_ERRORS.network);
  }

  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let parsed: unknown;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = undefined;
    }
  }
  if (!res.ok) {
    const payload = parsed as { error?: string; detail?: string } | undefined;
    throw new PortalError(res.status, mapStatus(res.status, payload?.error), payload?.detail);
  }
  return parsed as T;
}

let configCache: Promise<PortalConfig> | null = null;

function normalizeConfig(raw: unknown): PortalConfig {
  const value = (raw ?? {}) as Partial<PortalConfig>;
  const enabled = value.enabled === true;
  return {
    enabled,
    ticketsEnabled: enabled && value.ticketsEnabled !== false,
    communityEnabled: enabled && value.communityEnabled !== false,
    communityWsUrl: typeof value.communityWsUrl === "string" ? value.communityWsUrl : "",
  };
}

// Never throws: disabled, 404, network failure all resolve to the disabled
// config so core pages can mount the bell unconditionally.
export function fetchPortalConfig(force = false): Promise<PortalConfig> {
  if (!force && configCache) return configCache;
  configCache = portalRequest<PortalConfig>("GET", "/api/portal/config")
    .then(normalizeConfig)
    .catch(() => ({ ...DISABLED_PORTAL_CONFIG }));
  return configCache;
}

export function resetPortalConfigCache(): void {
  configCache = null;
}
