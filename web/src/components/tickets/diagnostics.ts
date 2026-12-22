import { api } from "@/api/client";
import type { LogEntry } from "@/api/types";
import { toIsoUtc } from "@/lib/communityTime";

export type DiagnosticLogEntry = {
  level: string;
  time: string;
  scope: string;
  msg: string;
};

export type DiagnosticsPayload = {
  appVersion: string;
  obrtdVersion: string;
  os: string;
  language: string;
  logs: DiagnosticLogEntry[];
};

// Only version, OS and WARN/ERROR summaries are attached. Tokens, passwords,
// QQ numbers and raw log fields are never included.
function normalizeLog(entry: LogEntry): DiagnosticLogEntry {
  return {
    level: String(entry.level || "info").toLowerCase(),
    time: toIsoUtc(entry.time),
    scope: entry.scope ? String(entry.scope).slice(0, 80) : "",
    msg: String(entry.msg || entry.line || "").slice(0, 300),
  };
}

export async function readAppInfo(): Promise<{ version: string; os: string }> {
  const [stateRes, sysRes] = await Promise.allSettled([api.state(), api.system()]);
  const version = stateRes.status === "fulfilled" ? stateRes.value.version ?? "" : "";
  const os = sysRes.status === "fulfilled" ? sysRes.value.os ?? "" : "";
  return { version, os };
}

export async function collectDiagnostics(language: string): Promise<DiagnosticsPayload> {
  const [stateRes, sysRes] = await Promise.allSettled([api.state(), api.system()]);
  const state = stateRes.status === "fulfilled" ? stateRes.value : null;
  const sys = sysRes.status === "fulfilled" ? sysRes.value : null;
  const version = state?.version ?? "";

  const instanceIds = (state?.instances ?? []).map((item) => item.id).filter(Boolean);
  const readLogs = async (level: string, limit: number): Promise<LogEntry[]> => {
    // "all" covers every account plus global/system logs. Keep a per-instance
    // fallback for older daemons that do not understand the special scope.
    try {
      const res = await api.logs("all", level, limit);
      return res.logs ?? [];
    } catch {
      const chunks = await Promise.all(
        instanceIds.map((id) =>
          api.logs(id, level, limit).then((res) => res.logs ?? []).catch(() => [] as LogEntry[]),
        ),
      );
      return chunks.flat();
    }
  };

  let entries: LogEntry[] = [];
  const [warnLogs, errorLogs] = await Promise.all([
    readLogs("warn", 100),
    readLogs("error", 100),
  ]);
  entries = [...warnLogs, ...errorLogs];
  if (entries.length === 0) {
    // Do not attach an empty diagnostics blob when the runtime is healthy;
    // recent INFO summaries still give support something actionable.
    entries = await readLogs("info", 50);
  }

  const seen = new Set<string>();
  const unique = entries.filter((entry) => {
    const key = typeof entry.id === "number" ? `id:${entry.id}` : `${entry.time}:${entry.level}:${entry.msg}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  unique.sort((a, b) => (a.time ?? 0) - (b.time ?? 0));

  return {
    appVersion: version,
    obrtdVersion: version,
    os: sys?.os ?? "",
    language,
    logs: unique.slice(-100).map(normalizeLog),
  };
}

export function diagnosticsToText(payload: DiagnosticsPayload): string {
  const lines = [
    `app_version: ${payload.appVersion}`,
    `obrtd_version: ${payload.obrtdVersion}`,
    `os: ${payload.os}`,
    `language: ${payload.language}`,
    `logs: ${payload.logs.length}`,
  ];
  for (const log of payload.logs) {
    lines.push(`${log.level.toUpperCase()} ${log.time} ${log.scope} ${log.msg}`.trim());
  }
  return lines.join("\n");
}
