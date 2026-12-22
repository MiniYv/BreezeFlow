import type { Locale } from "@/i18n";

/* Shapes mirror the JSON the Go server already returns. */

export type AdapterView = {
  kind: string;
  name: string;
  status: string;
  detail: string;
};

export type InstanceView = {
  avatarVersion?: number;
  id: string;
  enabled: boolean;
  uin: number;
  nickname: string;
  online: boolean;
  good: boolean;
  injected?: boolean;
  qqProcessRunning?: boolean;
  uptimeSec: number;
  source: string;
  profileDir?: string;
  autoInject?: boolean;
  autoLogin?: boolean;
  httpPort: number;
  wsPort: number;
  adapters: AdapterView[];
  messageFormat: string;
  eventsIn: number;
  eventsOut: number;
  actions: number;
  actionsFailed: number;
  subscribers: number;
  recentErrors?: string[];
  instanceConcurrency?: ConcurrencyLimit;
};

export type StateView = {
  version: string;
  uptimeSec: number;
  instances: InstanceView[];
  logLevel: string;
};

export type LogEntry = {
  id: number;
  time: number;
  level: string;
  scope?: string;
  msg: string;
  line?: string;
  fields?: Record<string, string>;
};

export type ActionEnvelope = {
  status: string;
  retcode: number;
  data: unknown;
  wording?: string;
};

export type QQProcess = {
  pid: number;
  main: boolean;
  injected: boolean;
  uin: number;
  nickname: string;
  avatarUrl: string;
  profileDir?: string;
  instanceId?: string;
};

export type QQScan = {
  processes: QQProcess[];
  clientPath: string;
  error?: string;
};

export type ServerSpec = {
  id: string;
  kind: "http" | "ws-server" | "ws-client" | "http-client";
  role: "Api" | "Event" | "Universal" | "";
  name: string;
  host: string;
  port: number;
  path: string;
  token: string;
  suffix: string;
  enabled: boolean;
  target: string;
  retrySecond: number;
  messageFormat: string;
  report: boolean;
  reportUrl: string;
  maxPayload: number;
  maxBody: number;
  permissionGroupId?: string;
  instanceId?: string;
  rateLimit?: RateLimitOverride | null;
  concurrency?: ConcurrencyLimit | null;
};

export type ServerView = ServerSpec & {
  status: string;
  detail: string;
};

export type RateLimit = {
  count: number;
  window: string;
};

// Server-level rate override; absent means inherit the permission group default.
export type RateLimitOverride = RateLimit & {
  enabled: boolean;
};

export type ConcurrencyLimit = {
  enabled: boolean;
  max: number;
};

export type ActionPermission = {
  enabled: boolean;
  inheritLimit: boolean;
  limitEnabled: boolean;
  limit: RateLimit;
};

export type PermissionProtocol = "onebot" | "mcp";

export type PermissionGroup = {
  id: string;
  protocol?: PermissionProtocol;
  name: string;
  description: string;
  builtin: boolean;
  deletable: boolean;
  actions: Record<string, ActionPermission>;
  defaultLimitEnabled: boolean;
  defaultLimit: RateLimit;
  defaultConcurrency: ConcurrencyLimit;
};

export type PermissionAction = {
  name: string;
  category: string;
  summary: string;
  locked: boolean;
};

export type PermissionBindings = {
  mcpPermissionGroupId: string;
  serverCounts: Record<string, number>;
};

export type InjectResult = {
  pid: number;
  launched: boolean;
  uin: number;
  nickname: string;
  avatarUrl: string;
  httpPort: number;
  wsPort: number;
  instance: string;
};

export type LoginRequest = { token: string; totp?: string };
export type LoginReply = { ok: boolean; error?: string };

export type SystemStat = {
  os: string;
  cpuName: string;
  cpuPercent: number;
  memUsed: number;
  memTotal: number;
  swapUsed: number;
  swapTotal: number;
  diskUsed: number;
  diskTotal: number;
};

export type LocaleCode = Locale;

export type EventFilterKind = "private" | "group";
export type EventFilterMode = "blacklist" | "whitelist";

export type EventFilterEntry = {
  /** 0 or absent applies to every account; otherwise the owning self UIN. */
  account?: number;
  kind: EventFilterKind;
  uin: number;
  name?: string;
  avatar?: string;
  nameSource?: "api" | "manual";
};

export type EventFilterState = {
  enabled: boolean;
  mode: EventFilterMode;
  entries: EventFilterEntry[];
  counts?: Record<string, number>;
};

export type RegistryAccount = {
  uin: number;
  instanceId: string;
  profileDir?: string;
  autoInject: boolean;
  nickname?: string;
};

export type TotpStatus = {
  enabled: boolean;
  recoveryLeft: number;
};

export type TotpSetup = {
  secret: string;
  otpauthUrl: string;
  recoveryCodes: string[];
};

export type TotpOk = { ok: boolean };

export type TotpRecovery = { recoveryCodes: string[] };

export type NetworkSettings = {
  host: string;
  port: number;
};

export type NtpStatus = {
  server: string;
  offsetMs: number;
  checkedAt: number;
  ok: boolean;
  error?: string;
};
