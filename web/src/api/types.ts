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
  uptimeSec: number;
  source: string;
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
};

export type QQScan = {
  processes: QQProcess[];
  clientPath: string;
  error?: string;
};

export type ServerSpec = {
  id: string;
  kind: "http" | "ws-server" | "milky" | "ws-client" | "http-client";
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
};

export type ServerView = ServerSpec & {
  status: string;
  detail: string;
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

export type LoginRequest = { token: string };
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
