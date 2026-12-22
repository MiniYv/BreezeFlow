import { useCallback, useEffect, useState } from "react";
import { PlugZap, RefreshCw, Snowflake, LogOut } from "lucide-react";
import { useNavigate } from "react-router-dom";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card, CardTitle } from "@/components/ui/Card";
import { Avatar } from "@/components/ui/Avatar";
import { Button } from "@/components/ui/Button";
import { Badge, Dot } from "@/components/ui/Badge";
import { useToast } from "@/components/ui/Toast";
import { api, ApiError } from "@/api/client";
import { useLocale } from "@/i18n";
import { usePolling } from "@/hooks/usePolling";
import { resolveInstanceId, useInstanceScope } from "@/hooks/useInstanceScope";
import { instanceDisplayName, useInstanceDirectory } from "@/hooks/useInstanceDirectory";
import { NotificationBell } from "@/components/community/NotificationBell";
import type { InjectResult, InstanceView, QQScan, StateView } from "@/api/types";

function duration(sec: number, t: (k: string) => string): string {
  if (sec < 60) return `${sec}${t("common.units.second")}`;
  if (sec < 3600) return `${Math.floor(sec / 60)}${t("common.units.minute")}`;
  if (sec < 86400) return `${Math.floor(sec / 3600)}${t("common.units.hour")}`;
  return `${Math.floor(sec / 86400)}${t("common.units.day")}`;
}


// Ring is a circular progress gauge. It eases to each new value with a CSS
// transition instead of spinning: a continuous animation repaints every frame
// and makes the whole page feel heavy.
function Ring({ percent, label, color }: { percent: number; label: string; color: string }) {
  const p = Math.max(0, Math.min(100, percent));
  const r = 32;
  const c = 2 * Math.PI * r;
  const offset = c * (1 - p / 100);
  return (
    <div className="flex flex-col items-center gap-2">
      <div className="relative h-[84px] w-[84px]">
        <svg viewBox="0 0 84 84" className="h-full w-full -rotate-90">
          <circle cx="42" cy="42" r={r} fill="none" stroke="#eceff1" strokeWidth="7" />
          <circle
            cx="42" cy="42" r={r} fill="none" stroke={color} strokeWidth="7"
            strokeLinecap="round" strokeDasharray={c} strokeDashoffset={offset}
            style={{ transition: "stroke-dashoffset 900ms cubic-bezier(.22,.61,.36,1)" }}
          />
        </svg>
        <div className="absolute inset-0 grid place-items-center">
          <span className="text-base font-semibold text-flow-ink">{Math.round(p)}%</span>
        </div>
      </div>
      <span className="text-xs text-flow-mute">{label}</span>
    </div>
  );
}

function Bar({ label, used, total, color }: { label: string; used: number; total: number; color: string }) {
  const pct = total > 0 ? Math.max(0, Math.min(100, (used / total) * 100)) : 0;
  return (
    <div>
      <div className="mb-1 flex items-center justify-between text-xs">
        <span className="text-flow-mute">{label}</span>
        <span className="font-mono text-flow-ink">{formatBytes(used)} / {total > 0 ? formatBytes(total) : "-"}</span>
      </div>
      <div className="h-2 w-full overflow-hidden rounded-full bg-black/5">
        <div
          className="h-full rounded-full"
          style={{ width: `${pct}%`, background: color, transition: "width 900ms cubic-bezier(.22,.61,.36,1)" }}
        />
      </div>
    </div>
  );
}

function formatBytes(n: number): string {
  if (!n || n <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i += 1; }
  return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${units[i]}`;
}


function clearLocalIdentity(): void {
  try {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith("bf.community.") || key === "bf.tickets.index") localStorage.removeItem(key);
    }
  } catch {
    // storage is best-effort only
  }
}

export default function Dashboard() {
  const { t } = useLocale();
  const toast = useToast();
  const navigate = useNavigate();
  const { instanceId, setInstanceId } = useInstanceScope();
  const [injecting, setInjecting] = useState(false);
  const [lastInject, setLastInject] = useState<InjectResult | null>(null);
  // Remember the last account so a reload paints the real avatar instead of the
  // placeholder while the first state poll is still in flight.
  const [cachedUin] = useState(() => Number(window.localStorage.getItem("bf.lastUin") || 0));

  const logout = async () => {
    try {
      await api.logout();
    } finally {
      clearLocalIdentity();
      navigate("/login", { replace: true });
    }
  };

  const loadState = useCallback(() => api.state(), []);
  const loadScan = useCallback(() => api.scan(), []);
  const directory = useInstanceDirectory();

  const state = usePolling<StateView>(loadState, 2000);
  const scan = usePolling<QQScan>(loadScan, 4000);
  // Stable loader: an inline lambda changes identity every render and re-arms 
  // the effect, which polled the endpoint every frame and kept the rings spinning.
  const loadSystem = useCallback(() => api.system(), []);
  const sys = usePolling(loadSystem, 5000);

  const instances = directory.instances;
  const scopedId = resolveInstanceId(instanceId, instances);
  const primary: InstanceView | null = instances.find((item) => item.id === scopedId) ?? null;
  useEffect(() => {
    if (primary?.uin) window.localStorage.setItem("bf.lastUin", String(primary.uin));
  }, [primary?.uin]);
  const injected = primary?.online ?? false;
  const avatarUin = primary?.uin ?? (instances.length > 0 ? cachedUin : 0);
  const allProcesses = scan.data?.processes ?? [];
  const processes = primary
    ? allProcesses.filter(
        (item) =>
          (!!item.instanceId && item.instanceId === primary.id) ||
          (!!item.profileDir && !!primary.profileDir && item.profileDir === primary.profileDir) ||
          (!!item.uin && !!primary.uin && item.uin === primary.uin),
      )
    : [];
  const running = processes.length > 0;

  const inject = async () => {
    setInjecting(true);
    try {
      if (!scopedId) {
        throw new Error(t("dashboard.inject.noProcess"));
      }
      // The selected account tab names the instance explicitly. PID 0 means:
      // attach to that account's profile process or launch it when none exists.
      const result = await api.inject(0, false, scopedId);
      setLastInject(result);
      toast.show(t("dashboard.inject.detected"));
      void directory.refresh();
      state.reload();
      scan.reload();
    } catch (err) {
      const message = err instanceof ApiError ? err.message : String(err);
      toast.show(`${t("dashboard.inject.failed")}: ${message}`, "bad");
    } finally {
      setInjecting(false);
    }
  };

  const detach = async () => {
    try {
      await api.detach();
      toast.show(t("common.status.disabled"));
      void directory.refresh();
      state.reload();
    } catch (err) {
      toast.show(String(err), "bad");
    }
  };

  return (
    <AppShell>
      <PageHeader
        title={t("dashboard.title")}
        subtitle={t("dashboard.subtitle")}
        action={
          <div className="flex items-center gap-2">
            <NotificationBell />
            <Button variant="ghost" onClick={() => void logout()}>
              <LogOut className="h-4 w-4" />
              {t("dashboard.logout")}
            </Button>
          </div>
        }
      />

      <div className="grid gap-6 lg:grid-cols-3">
        {instances.length > 1 ? (
          <div className="lg:col-span-3 flex flex-wrap items-center gap-2" role="tablist">
            {instances.map((inst) => (
              <button
                key={inst.id}
                type="button"
                role="tab"
                aria-selected={inst.id === scopedId}
                data-testid={`dashboard-instance-${inst.id}`}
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
        <Card className="lg:col-span-2">
          <div className="flex items-start justify-between gap-4">
            <div className="flex-1">
              <CardTitle title={t("dashboard.inject.cardTitle")} hint={t("dashboard.inject.cardHint")} />

              <div className="mb-5 flex items-center gap-3">
                <Badge tone={injected ? "ok" : "mute"}>
                  <Dot tone={injected ? "ok" : "mute"} />
                  {injected ? t("common.status.injected") : t("common.status.notInjected")}
                </Badge>
                {lastInject ? (
                  <span className="text-xs text-flow-mute">
                    pid {lastInject.pid} · {lastInject.uin} {instanceDisplayName(instances.find((item) => item.uin === lastInject.uin) ?? primary)}
                  </span>
                ) : null}
              </div>

              <div className="mb-5 flex flex-wrap items-center gap-3">
                <Button size="lg" onClick={() => void inject()} disabled={injecting || !scopedId}>
                  <PlugZap className="h-4 w-4" />
                  {injecting ? t("dashboard.inject.buttonRunning") : t("dashboard.inject.button")}
                </Button>
                <Button variant="ghost" onClick={() => scan.reload()}>
                  <RefreshCw className="h-4 w-4" />
                  {t("dashboard.inject.scan")}
                </Button>
                {injected ? (
                  <Button variant="ghost" onClick={() => void detach()}>
                    <Snowflake className="h-4 w-4" />
                    {t("dashboard.inject.detach")}
                  </Button>
                ) : null}
              </div>
            </div>

            <div className="flex shrink-0 flex-col items-center gap-2 pl-2">
                  <div className="relative">
                    <Avatar uin={avatarUin} size={88} version={primary?.avatarVersion ?? 0} />
                  </div>
              <div className="text-center">
                <p className="text-sm font-medium text-flow-ink">
                  {primary ? instanceDisplayName(primary) : t("dashboard.inject.emptyAccount")}
                </p>
                <p className="font-mono text-xs text-flow-mute">
                  {primary?.uin ? String(primary.uin) : ""}
                </p>
              </div>
            </div>
          </div>

          <div className="rounded-xl bg-black/[0.02] p-4 text-sm">
            {processes.length === 0 ? (
              <p className="text-flow-mute">{t("dashboard.inject.noProcess")}</p>
            ) : (
              <ul className="flex flex-col gap-1.5">
                {processes.map((proc) => (
                  <li key={proc.pid} className="flex items-center gap-2">
                    <Dot tone="mute" />
                    <span className="font-mono text-xs">pid {proc.pid}</span>
                    {proc.main ? <Badge tone="info">{t("dashboard.inject.pid")}</Badge> : null}
                  </li>
                ))}
              </ul>
            )}
            {!running ? (
              <p className="mt-3 text-xs text-flow-mute">{t("dashboard.inject.willLaunch")}</p>
            ) : null}
          </div>
        </Card>

        <Card>
          <CardTitle title={t("dashboard.stats.uptime")} />
          <p className="text-3xl font-semibold text-flow-ink">
            {duration(state.data?.uptimeSec ?? 0, t)}
          </p>
          <dl className="mt-5 grid grid-cols-2 gap-3 text-sm">
            {[
              ["eventsIn", primary?.eventsIn ?? 0],
              ["eventsOut", primary?.eventsOut ?? 0],
              ["actions", primary?.actions ?? 0],
              ["failed", primary?.actionsFailed ?? 0],
              ["subscribers", primary?.subscribers ?? 0],
            ].map(([key, value]) => (
              <div key={String(key)} className="rounded-xl bg-black/[0.02] px-3 py-2">
                <dt className="text-xs text-flow-mute">{t(`dashboard.stats.${key}`)}</dt>
                <dd className="font-medium text-flow-ink">{String(value)}</dd>
              </div>
            ))}
          </dl>
        </Card>

        <Card className="lg:col-span-3">
          <CardTitle title={t("dashboard.instance.title")} />
          {primary ? (
            <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4 text-sm">
              <div>
                <p className="text-xs text-flow-mute">{t("instances.columns.account")}</p>
                <p className="font-medium">{primary.uin || "-"}</p>
                <p className="text-xs text-flow-mute">{instanceDisplayName(primary)}</p>
              </div>
              <div>
                <p className="text-xs text-flow-mute">{t("dashboard.instance.ports")}</p>
                <p className="font-mono text-xs">
                  {t("instances.ports.http")} {primary.httpPort} / {t("instances.ports.ws")}{" "}
                  {primary.wsPort}
                </p>
              </div>
              <div>
                <p className="text-xs text-flow-mute">{t("dashboard.instance.adapters")}</p>
                <div className="mt-1 flex flex-wrap gap-1.5">
                  {primary.adapters.map((adapter) => (
                    <Badge key={adapter.name} tone={adapter.status === "ok" ? "ok" : "bad"}>
                      {adapter.name}
                    </Badge>
                  ))}
                </div>
              </div>
              <div>
                <p className="text-xs text-flow-mute">{t("dashboard.instance.errors")}</p>
                {(primary.recentErrors ?? []).length === 0 ? (
                  <p className="text-xs text-flow-mute">{t("common.empty")}</p>
                ) : (
                  <ul className="mt-1 space-y-1">
                    {(primary.recentErrors ?? []).slice(0, 3).map((item, index) => (
                      <li key={`${item}-${index}`} className="truncate text-xs text-flow-clay">
                        {item}
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </div>
          ) : (
            <p className="text-sm text-flow-mute">{t("dashboard.instance.noInstance")}</p>
          )}
        </Card>

        <Card className="lg:col-span-3">
          <CardTitle title={t("dashboard.system.title")} />
          <div className="mt-2 flex flex-col gap-6 lg:flex-row lg:items-center">
            <div className="flex items-center gap-8">
              <Ring percent={sys.data?.cpuPercent ?? 0} label="CPU" color="#4a9d9a" />
              <Ring
                percent={sys.data && sys.data.memTotal > 0 ? (sys.data.memUsed / sys.data.memTotal) * 100 : 0}
                label={t("dashboard.system.memory")} color="#e8b86d"
              />
            </div>
            <div className="flex-1 space-y-4">
              <Bar
                label={`${t("dashboard.system.disk")} · ${t("dashboard.system.used")}`}
                used={sys.data?.diskUsed ?? 0} total={sys.data?.diskTotal ?? 0} color="#4a9d9a"
              />
              <Bar
                label={`${t("dashboard.system.swap")} · ${t("dashboard.system.used")}`}
                used={sys.data?.swapUsed ?? 0} total={sys.data?.swapTotal ?? 0} color="#e8b86d"
              />
            </div>
          </div>
          <div className="mt-5 space-y-1 border-t border-black/5 pt-4 text-xs">
            <p className="truncate text-flow-ink">
              <span className="text-flow-mute">{t("dashboard.system.os")}: </span>
              {sys.data?.os || "-"}
            </p>
            <p className="truncate text-flow-ink">
              <span className="text-flow-mute">CPU: </span>{sys.data?.cpuName || "-"}
            </p>
            <p className="text-flow-ink">
              <span className="text-flow-mute">{t("dashboard.system.protocol")}: </span>Golang
            </p>
          </div>
        </Card>
      </div>
    </AppShell>
  );
}
