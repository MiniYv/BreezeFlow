import { useCallback, useEffect, useRef, useState } from "react";
import { Pause, Play } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { Badge } from "@/components/ui/Badge";
import { api } from "@/api/client";
import { useLocale } from "@/i18n";
import { resolveInstanceId, useInstanceScope } from "@/hooks/useInstanceScope";
import { instanceDisplayName, useInstanceDirectory } from "@/hooks/useInstanceDirectory";
import type { LogEntry } from "@/api/types";

const LEVELS = ["debug", "info", "warn", "error"];
const MAX_ROWS = 400;

// The backend renders one plain line per entry; colour is decided here from the
// marks it carries, so system, incoming, outgoing and event lines stay distinct.
function lineTone(row: LogEntry): string {
  if (row.level === "error") return "text-flow-clay";
  if (row.level === "warn") return "text-flow-amber";
  const line = row.line ?? "";
  if (line.includes("\u2726 SYS")) return "text-flow-teal";
  if (line.includes("\u25b6")) {
    if (line.includes("\u2192")) return "text-flow-sakura";
    return "text-flow-blue";
  }
  if (line.includes("\u25cf")) return "text-flow-teal";
  return "text-flow-ink/80";
}

export default function Logs() {
  const { t, messages } = useLocale();
  const { instanceId, setInstanceId } = useInstanceScope();
  const [level, setLevel] = useState("info");
  const [channel, setChannel] = useState<"all" | "system" | "audit">("all");
  const [rows, setRows] = useState<LogEntry[]>([]);
  const [follow, setFollow] = useState(true);
  const [live, setLive] = useState(false);
  const scroller = useRef<HTMLDivElement | null>(null);
  const seenIds = useRef<Set<number>>(new Set());

  const { instances } = useInstanceDirectory();
  const scopedId =
    instanceId === "all" || instanceId === "system"
      ? instanceId
      : resolveInstanceId(instanceId, instances);

  // Every delivery path (initial load, SSE, catch-up poll) funnels through this
  // one sink: ids deduplicate the double delivery so a record shows once, and
  // the merge is sorted by id because arrival order is racy -- the initial dump
  // can lose to the live stream on a slow link, which used to pin older blocks
  // below newer ones after a refresh.
  const addRows = useCallback((incoming: LogEntry[]) => {
    const fresh = incoming.filter((r) => !seenIds.current.has(r.id));
    if (fresh.length === 0) return;
    fresh.forEach((r) => seenIds.current.add(r.id));
    setRows((prev) => {
      const next = [...prev, ...fresh].sort((a, b) => a.id - b.id);
      return next.length > MAX_ROWS ? next.slice(next.length - MAX_ROWS) : next;
    });
  }, []);

  const load = useCallback(async () => {
    if (!scopedId) return;
    try {
      const res = await api.logs(scopedId, level, MAX_ROWS);
      addRows(res.logs ?? []);
    } catch {
      setRows([]);
    }
  }, [level, addRows, scopedId]);

  // A level change invalidates every row already on screen: drop them and reset
  // dedupe so the re-filtered history and stream repopulate cleanly.
  useEffect(() => {
    setRows([]);
    seenIds.current = new Set();
  }, [level, scopedId]);

  useEffect(() => {
    void load();
  }, [load]);

  // SSE keeps the view live; a closed stream falls back to polling.
  useEffect(() => {
    if (!scopedId) return;
    const source = new EventSource(
      `/api/instances/${encodeURIComponent(scopedId)}/logs/stream?level=${encodeURIComponent(level)}`,
    );
    source.onopen = () => setLive(true);
    source.onerror = () => setLive(false);
    source.onmessage = (event) => {
      try {
        const entry = JSON.parse(event.data) as LogEntry;
        addRows([entry]);
      } catch {
        // A malformed frame is skipped; the stream stays open.
      }
    };
    return () => {
      source.close();
    };
  }, [level, addRows, scopedId]);

  // Catch-up reconciliation: pulls records after the newest seen id. This is
  // what keeps the page current even when the SSE stream is buffered or cut by
  // a proxy -- SSE alone proved unreliable on some networks.
  useEffect(() => {
    if (!scopedId) return;
    const beat = window.setInterval(async () => {
      if (document.visibilityState !== "visible") return;
      const last = rows.length > 0 ? rows[rows.length - 1].id : 0;
      try {
        const res = await api.logs(scopedId, level, 200, last);
        addRows(res.logs ?? []);
      } catch {
        // A failed beat just waits for the next one.
      }
    }, 4000);
    return () => clearInterval(beat);
  }, [level, rows, addRows, scopedId]);

  useEffect(() => {
    if (!follow || !scroller.current) return;
    // The new rows have not laid out when the effect runs, so the scroll target
    // would be stale; one frame later the height is final.
    const stick = () => {
      const el = scroller.current;
      if (el) el.scrollTop = el.scrollHeight;
    };
    stick();
    const id = requestAnimationFrame(stick);
    const id2 = requestAnimationFrame(() => requestAnimationFrame(stick));
    return () => {
      cancelAnimationFrame(id);
      cancelAnimationFrame(id2);
    };
  }, [rows, follow]);

  return (
    <AppShell>
      <PageHeader title={t("logs.title")} subtitle={t("logs.subtitle")} />

      {instances.length > 0 ? (
        <div className="mb-5 flex flex-wrap gap-2" role="tablist">
          {[
            { id: "all", label: t("logs.channel.all") },
            { id: "system", label: t("logs.channel.system") },
          ].map((scope) => (
            <button
              key={scope.id}
              type="button"
              role="tab"
              aria-selected={scope.id === scopedId}
              data-testid={`logs-scope-${scope.id}`}
              onClick={() => setInstanceId(scope.id)}
              className={`rounded-xl px-4 py-2 text-sm font-medium transition-colors ${
                scope.id === scopedId
                  ? "bg-flow-teal text-white"
                  : "bg-black/[0.03] text-flow-ink/75 hover:bg-black/[0.06]"
              }`}
            >
              {scope.label}
            </button>
          ))}
          {instances.map((inst) => (
            <button
              key={inst.id}
              type="button"
              role="tab"
              aria-selected={inst.id === scopedId}
              data-testid={`logs-instance-${inst.id}`}
              onClick={() => setInstanceId(inst.id)}
              className={`rounded-xl px-4 py-2 text-sm font-medium transition-colors ${
                inst.id === scopedId
                  ? "bg-flow-teal text-white"
                  : "bg-black/[0.03] text-flow-ink/75 hover:bg-black/[0.06]"
              }`}
            >
              {instanceDisplayName(inst)}
            </button>
          ))}
        </div>
      ) : null}

      <Card padded={false}>
        <div className="flex flex-wrap items-center gap-3 border-b border-black/5 px-6 py-4">
          <select
            value={level}
            onChange={(event) => setLevel(event.target.value)}
            className="rounded-lg border border-black/10 bg-white px-3 py-1.5 text-sm outline-none"
          >
            {LEVELS.map((item) => (
              <option key={item} value={item}>
                {messages.common.level[item as keyof typeof messages.common.level]}
              </option>
            ))}
          </select>

          <select
            value={channel}
            data-testid="logs-channel"
            aria-label={t("logs.filters.channel")}
            onChange={(event) => setChannel(event.target.value as "all" | "system" | "audit")}
            className="rounded-lg border border-black/10 bg-white px-3 py-1.5 text-sm outline-none"
          >
            <option value="all">{t("logs.channel.all")}</option>
            <option value="system">{t("logs.channel.system")}</option>
            <option value="audit">{t("logs.channel.audit")}</option>
          </select>

          <Button size="sm" variant="ghost" onClick={() => setFollow((prev) => !prev)}>
            {follow ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
            {t("logs.filters.follow")}
          </Button>

          <Badge tone={live ? "ok" : "warn"}>
            {live ? t("logs.stream.live") : t("logs.stream.reconnecting")}
          </Badge>
        </div>

        <div ref={scroller} className="max-h-[60vh] overflow-y-auto px-6 py-4">
          {rows.length === 0 ? (
            <p className="py-8 text-center text-sm text-flow-mute">{t("logs.empty")}</p>
          ) : (
            <ul className="space-y-1 font-mono text-xs">
              {rows
                .filter(
                  (row) =>
                    channel === "all" || (channel === "audit") === (row.scope === "audit"),
                )
                .map((row) => (
                  <li key={`${row.id}-${row.time}`} className={lineTone(row)}>
                    {row.line || `${new Date(row.time).toLocaleTimeString()} ${row.level} ${row.msg}`}
                  </li>
                ))}
            </ul>
          )}
        </div>
      </Card>
    </AppShell>
  );
}
