import { useCallback, useEffect, useState } from "react";
import { KeyRound, Pencil, Plus, Power, RotateCcw, Trash2 } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card } from "@/components/ui/Card";
import { Avatar } from "@/components/ui/Avatar";
import { Button } from "@/components/ui/Button";
import { Badge, Dot } from "@/components/ui/Badge";
import { Toggle } from "@/components/ui/Toggle";
import { useToast } from "@/components/ui/Toast";
import { RateControls } from "@/components/permissions/RateControls";
import { api } from "@/api/client";
import { errorMessage } from "@/api/errors";
import { useLocale } from "@/i18n";
import { generateStrongToken } from "@/lib/token";
import { usePolling } from "@/hooks/usePolling";
import { instanceDisplayName, useInstanceDirectory } from "@/hooks/useInstanceDirectory";
import type { ConcurrencyLimit, InstanceView, PermissionGroup, ServerView } from "@/api/types";
import {
  INSTANCE_CONCURRENCY,
  SERVER_CONCURRENCY,
  blankServerForm,
  clampInt,
  clampRate,
  normalizeConcurrency,
  rateLabel,
  serverFormFromView,
  serverSpecFromForm,
  withCountSuffix,
  type ServerFormState,
} from "@/lib/permissions";

const KINDS = ["http", "ws-server", "ws-client", "http-client"] as const;
type Kind = (typeof KINDS)[number];

function statusTone(status: string): "ok" | "bad" | "warn" | "mute" {
  if (status === "ok") return "ok";
  if (status === "error" || status === "down") return "bad";
  if (status === "pending" || status === "unsupported") return "warn";
  return "mute";
}

export default function Instances() {
  const { t } = useLocale();
  const toast = useToast();
  const [form, setForm] = useState<ServerFormState | null>(null);
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [permissionGroups, setPermissionGroups] = useState<PermissionGroup[]>([]);
  const [concurrencyDrafts, setConcurrencyDrafts] = useState<Record<string, ConcurrencyLimit>>({});
  const [ownerId, setOwnerId] = useState("");
  const [addOpen, setAddOpen] = useState(false);
  const [newUin, setNewUin] = useState("");
  const [newNickname, setNewNickname] = useState("");
  const [newProfileDir, setNewProfileDir] = useState("");
  const [adding, setAdding] = useState(false);

  useEffect(() => {
    let alive = true;
    void api
      .permissionGroups()
      .then((reply) => {
        // OneBot servers may bind only OneBot groups. The MCP default group
        // shares the default display name; showing it here duplicated it.
        if (alive) setPermissionGroups(reply.groups.filter((group) => group.protocol !== "mcp"));
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  const directory = useInstanceDirectory();
  const rows = directory.instances;
  // Owner of the servers list: either the pinned account or the first account.
  useEffect(() => {
    setOwnerId((cur) => (cur && rows.some((row) => row.id === cur) ? cur : rows[0]?.id ?? ""));
  }, [rows]);
  const instance = rows.find((row) => row.id === ownerId) ?? null;

  const loadServers = useCallback(
    async () => (instance ? (await api.servers(instance.id)).servers : []),
    [instance?.id],
  );
  const srvPoll = usePolling<ServerView[]>(loadServers, 2500);
  const servers = srvPoll.data ?? [];

  const submitAccount = async () => {
    const uin = Number(newUin.trim());
    if (!Number.isSafeInteger(uin) || uin <= 0) {
      toast.show(t("instances.account.invalidUin"), "bad");
      return;
    }
    setAdding(true);
    try {
      const result = await api.addRegistryAccount(
        uin,
        newNickname.trim(),
        newProfileDir.trim() || undefined,
      );
      toast.show(t("instances.account.added"));
      setNewUin("");
      setNewNickname("");
      setNewProfileDir("");
      setAddOpen(false);
      if (result.account?.instanceId) setOwnerId(result.account.instanceId);
      void directory.refresh();
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    } finally {
      setAdding(false);
    }
  };

  // Picking a port the running adapters already hold would make a brand-new entry
  // fail to bind and look like an edit of the old one, so start past the highest
  // port in use.
  const freePort = (): number => {
    let port = 3000;
    const used = new Set(servers.map((s) => s.port).filter((p) => p > 0));
    while (used.has(port)) port += 1;
    return port;
  };

  const openCreate = () => {
    setEditing(false);
    setForm({ ...blankServerForm(freePort()), instanceId: instance?.id ?? "" });
  };

  const openEdit = (spec: ServerView) => {
    setEditing(true);
    setForm({
      ...serverFormFromView(spec),
      instanceId: instance?.id ?? spec.instanceId ?? "",
    });
  };

  const closeForm = () => {
    setForm(null);
    setEditing(false);
  };

  const save = async () => {
    if (!form || !instance) return;
    if (form.port < 1 || form.port > 65535) {
      toast.show(t("instances.server.invalidPort"), "bad");
      return;
    }
    setBusy(true);
    try {
      const payload = { ...serverSpecFromForm(form), instanceId: instance.id };
      if (editing) await api.updateServer(instance.id, form.id, payload);
      else await api.createServer(instance.id, payload);
      toast.show(editing ? t("instances.updated") : t("instances.added"));
      closeForm();
      srvPoll.reload();
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    } finally {
      setBusy(false);
    }
  };

  const remove = async (spec: ServerView) => {
    if (!instance || !window.confirm(t("instances.server.confirmRemove"))) return;
    try {
      await api.deleteServer(instance.id, spec.id);
      toast.show(t("instances.removed"));
      srvPoll.reload();
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    }
  };

  const isDisabled = (row: InstanceView) => !row.enabled && row.autoInject !== true;

  const toggle = async (row: InstanceView) => {
    const enable = isDisabled(row);
    if (!enable && !window.confirm(t("instances.confirmDisable"))) return;
    try {
      // Persist both flags so the next launch and auto-inject skip this account
      // until the panel re-enables it.
      await api.patchInstance(row.id, { enabled: enable, autoInject: enable });
      if (row.uin > 0) {
        try {
          await api.setRegistryAutoInject(row.uin, enable);
        } catch {
          // Best effort: legacy instances without a registry row still stop.
        }
      }
      toast.show(t("instances.updated"));
      void directory.refresh();
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    }
  };

  const setFlag = async (row: InstanceView, patch: Record<string, unknown>) => {
    try {
      await api.patchInstance(row.id, patch);
      toast.show(t("instances.updated"));
      void directory.refresh();
    } catch (err) {
      toast.show(`${t("instances.updateFailed")}: ${errorMessage(err)}`, "bad");
    }
  };

  const removeInstance = async (row: InstanceView) => {
    if (!window.confirm(t("instances.confirmDelete"))) return;
    try {
      await api.deleteInstance(row.id);
      toast.show(t("instances.deleted"));
      void directory.refresh();
    } catch (err) {
      toast.show(`${t("instances.deleteFailed")}: ${errorMessage(err)}`, "bad");
    }
  };

  const restart = async (row: InstanceView) => {
    try {
      await api.restartInstance(row.id);
      toast.show(t("instances.restarted"));
      void directory.refresh();
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    }
  };

  const concurrencyOf = (row: InstanceView): ConcurrencyLimit =>
    concurrencyDrafts[row.id] ?? normalizeConcurrency(row.instanceConcurrency, INSTANCE_CONCURRENCY);

  const updateInstanceConcurrency = async (row: InstanceView, next: ConcurrencyLimit) => {
    const previous = concurrencyOf(row);
    const clamped: ConcurrencyLimit = {
      enabled: next.enabled,
      max: clampInt(next.max, INSTANCE_CONCURRENCY.min, INSTANCE_CONCURRENCY.max, INSTANCE_CONCURRENCY.fallback),
    };
    setConcurrencyDrafts((current) => ({ ...current, [row.id]: clamped }));
    try {
      await api.patchInstance(row.id, { instanceConcurrency: clamped });
      toast.show(t("instances.server.instanceConcurrencySaved"));
      void directory.refresh();
    } catch (err) {
      setConcurrencyDrafts((current) => ({ ...current, [row.id]: previous }));
      toast.show(
        `${t("instances.server.instanceConcurrencyFailed")}: ${errorMessage(err)}`,
        "bad",
      );
    }
  };

  const groupName = (id?: string) => {
    const key = id && id !== "" ? id : "default";
    return permissionGroups.find((group) => group.id === key)?.name ?? key;
  };

  const field = (label: string, node: React.ReactNode) => (
    <label className="block">
      <span className="mb-1 block text-xs font-medium text-flow-mute">{label}</span>
      {node}
    </label>
  );

  const inputClass =
    "w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal";

  const selectedGroup = form?.permissionGroupId || "default";
  const selectedGroupMissing =
    Boolean(form) && !permissionGroups.some((group) => group.id === selectedGroup);

  return (
    <AppShell>
      <PageHeader
        title={t("instances.title")}
        subtitle={t("instances.subtitle")}
        action={
          <Button size="sm" variant="ghost" onClick={() => setAddOpen((open) => !open)}>
            <Plus className="h-3.5 w-3.5" />
            {t("instances.account.add")}
          </Button>
        }
      />

      {addOpen ? (
        <Card className="mb-6">
          <div className="mb-4">
            <h2 className="text-base font-semibold">{t("instances.account.title")}</h2>
            <p className="text-xs text-flow-mute">{t("instances.account.hint")}</p>
          </div>
          <div className="grid gap-4 sm:grid-cols-3">
            {field(
              t("instances.account.uinPlaceholder"),
              <input
                data-testid="account-add-uin"
                value={newUin}
                onChange={(event) => setNewUin(event.target.value)}
                placeholder={t("instances.account.uinPlaceholder")}
                className={inputClass}
              />,
            )}
            {field(
              t("instances.account.nickname"),
              <input
                data-testid="account-add-nickname"
                value={newNickname}
                onChange={(event) => setNewNickname(event.target.value)}
                className={inputClass}
              />,
            )}
            {field(
              t("instances.card.profileDir"),
              <input
                data-testid="account-add-profile"
                value={newProfileDir}
                onChange={(event) => setNewProfileDir(event.target.value)}
                placeholder={t("instances.account.profileDirPlaceholder")}
                className={inputClass}
              />,
            )}
          </div>
          <div className="mt-4 flex justify-end gap-2">
            <Button size="sm" variant="ghost" onClick={() => setAddOpen(false)} disabled={adding}>
              {t("common.cancel")}
            </Button>
            <Button size="sm" onClick={() => void submitAccount()} disabled={adding} testId="account-add-submit">
              {t("instances.account.add")}
            </Button>
          </div>
        </Card>
      ) : null}

      {rows.length > 0 ? (
        <div className="mb-6 grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {rows.map((row) => {
            const disabled = isDisabled(row);
            const limit = concurrencyOf(row);
            const injected = row.injected ?? row.online;
            const hasQQProc = typeof row.qqProcessRunning === "boolean";
            const qqProcRunning = row.qqProcessRunning === true;
            const topTone = hasQQProc
              ? injected
                ? row.online
                  ? "ok"
                  : "mute"
                : qqProcRunning
                  ? "info"
                  : "mute"
              : row.online
                ? "ok"
                : "mute";
            const topLabel = hasQQProc
              ? injected
                ? row.online
                  ? t("common.status.qqOnline")
                  : t("common.status.qqOffline")
                : qqProcRunning
                  ? t("common.status.qqRunning")
                  : t("common.status.qqStopped")
              : row.online
                ? t("common.status.online")
                : t("common.status.offline");
            return (
              <Card key={row.id}>
                <div data-testid={`instance-card-${row.id}`}>
                  <div className="flex items-start gap-3">
                    <Avatar uin={row.uin} size={48} version={row.avatarVersion ?? 0} />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <p className="truncate font-medium">{instanceDisplayName(row)}</p>
                          <p className="font-mono text-xs text-flow-mute">{row.uin || "-"}</p>
                        </div>
                        <Badge tone={topTone}>
                          <Dot tone={topTone} />
                          {topLabel}
                        </Badge>
                      </div>
                      <div className="mt-2 flex flex-wrap items-center gap-1.5">
                        <Badge tone={row.enabled ? "info" : "mute"}>
                          {row.enabled ? t("common.status.running") : t("common.status.stopped")}
                        </Badge>
                        <Badge tone={injected ? "ok" : "mute"}>
                          {injected ? t("common.status.injected") : t("common.status.notInjected")}
                        </Badge>
                        {disabled ? <Badge tone="warn">{t("common.status.disabled")}</Badge> : null}
                      </div>
                    </div>
                  </div>

                  <dl className="mt-4 space-y-1 text-xs">
                    <div className="flex items-center justify-between gap-2">
                      <dt className="text-flow-mute">{t("instances.columns.ports")}</dt>
                      <dd className="font-mono">
                        {t("instances.ports.http")} {row.httpPort || "-"} / {t("instances.ports.ws")} {row.wsPort || "-"}
                      </dd>
                    </div>
                    <div className="flex items-start justify-between gap-2">
                      <dt className="shrink-0 text-flow-mute">{t("instances.card.profileDir")}</dt>
                      <dd className="min-w-0 truncate font-mono" title={row.profileDir || ""}>
                        {row.profileDir || "-"}
                      </dd>
                    </div>
                  </dl>

                  <div
                    data-testid={`instance-concurrency-${row.id}`}
                    className="mt-4 rounded-xl bg-black/[0.02] px-3 py-2"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-flow-mute">
                        {t("instances.card.concurrency")}
                      </span>
                      <div className="flex items-center gap-2">
                        <Toggle
                          checked={limit.enabled}
                          label={t("instances.server.instanceConcurrencyEnable")}
                          testId={`instance-concurrency-enabled-${row.id}`}
                          onChange={(next) =>
                            void updateInstanceConcurrency(row, { ...limit, enabled: next })
                          }
                        />
                        <span className="text-xs text-flow-mute">
                          {limit.enabled
                            ? withCountSuffix(t("permissions.concurrency.value"), limit.max)
                            : t("instances.server.instanceConcurrencyUnlimited")}
                        </span>
                      </div>
                    </div>
                    <input
                      type="range"
                      aria-label={`${t("instances.card.concurrency")} ${row.id}`}
                      data-testid={`instance-concurrency-slider-${row.id}`}
                      min={INSTANCE_CONCURRENCY.min}
                      max={INSTANCE_CONCURRENCY.max}
                      step={1}
                      value={limit.max}
                      disabled={!limit.enabled}
                      onChange={(event) =>
                        void updateInstanceConcurrency(row, {
                          ...limit,
                          max: Number(event.target.value),
                        })
                      }
                      className={`mt-2 h-2 w-full accent-flow-teal disabled:cursor-not-allowed ${
                        limit.enabled ? "" : "opacity-50"
                      }`}
                    />
                  </div>

                  <div className="mt-3 flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      data-testid={`instance-auto-inject-${row.id}`}
                      aria-pressed={row.autoInject === true}
                      onClick={() => void setFlag(row, { autoInject: !(row.autoInject === true) })}
                      className={`inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-[11px] transition-colors ${
                        row.autoInject === true
                          ? "border-flow-teal/30 bg-flow-teal/10 text-flow-teal"
                          : "border-black/10 bg-white text-flow-mute hover:bg-black/5"
                      }`}
                    >
                      <span className={`h-1.5 w-1.5 rounded-full ${row.autoInject === true ? "bg-flow-teal" : "bg-black/20"}`} />
                      {t("instances.flags.autoInject")}
                    </button>
                    <button
                      type="button"
                      data-testid={`instance-auto-login-${row.id}`}
                      aria-pressed={row.autoLogin === true}
                      onClick={() => void setFlag(row, { autoLogin: !(row.autoLogin === true) })}
                      className={`inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-[11px] transition-colors ${
                        row.autoLogin === true
                          ? "border-flow-teal/30 bg-flow-teal/10 text-flow-teal"
                          : "border-black/10 bg-white text-flow-mute hover:bg-black/5"
                      }`}
                    >
                      <span className={`h-1.5 w-1.5 rounded-full ${row.autoLogin === true ? "bg-flow-teal" : "bg-black/20"}`} />
                      {t("instances.flags.autoLogin")}
                    </button>
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-2">
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => void restart(row)}
                      testId={`instance-restart-${row.id}`}
                    >
                      <RotateCcw className="h-3.5 w-3.5" />
                      {t("instances.actions.restart")}
                    </Button>
                    <Button
                      size="sm"
                      variant={disabled ? "subtle" : "danger"}
                      onClick={() => void toggle(row)}
                      testId={`instance-toggle-${row.id}`}
                    >
                      <Power className="h-3.5 w-3.5" />
                      {disabled ? t("instances.actions.enable") : t("instances.actions.disable")}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => void removeInstance(row)}
                      testId={`instance-delete-${row.id}`}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                      {t("instances.actions.remove")}
                    </Button>
                  </div>
                </div>
              </Card>
            );
          })}
        </div>
      ) : null}

      <Card padded={false}>
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-black/5 px-6 py-4">
          <div>
            <h2 className="text-base font-semibold">{t("instances.server.title")}</h2>
            <p className="text-xs text-flow-mute">{t("instances.server.hint")}</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {rows.length > 1 ? (
              <select
                data-testid="server-owner-select"
                aria-label={t("instances.server.ownerLabel")}
                value={instance?.id ?? ""}
                onChange={(event) => setOwnerId(event.target.value)}
                className="rounded-lg border border-black/10 bg-white px-3 py-1.5 text-xs outline-none focus:border-flow-teal"
              >
                {rows.map((row) => (
                  <option key={row.id} value={row.id}>
                    {instanceDisplayName(row)} ({row.uin || row.id})
                  </option>
                ))}
              </select>
            ) : null}
            <Button size="sm" onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" />
              {t("instances.actions.add")}
            </Button>
          </div>
        </div>

        {servers.length === 0 && !form ? (
          <p className="px-6 py-8 text-center text-sm text-flow-mute">{t("instances.server.empty")}</p>
        ) : null}

        {servers.length > 0 ? (
          <ul className="divide-y divide-black/[0.04]">
            {servers.map((spec) => (
              <li key={spec.id} className="flex flex-wrap items-center gap-3 px-6 py-4">
                <Dot tone={statusTone(spec.status) === "ok" ? "ok" : "mute"} />
                <div className="min-w-[180px] flex-1">
                  <p className="font-medium">{spec.name}</p>
                  <p className="font-mono text-xs text-flow-mute">
                    {spec.kind === "http" || spec.kind === "ws-server"
                      ? `${spec.host}:${spec.port}${spec.path}`
                      : spec.target}
                  </p>
                  <p
                    data-testid={`server-group-${spec.id}`}
                    className="text-xs text-flow-mute"
                  >
                    {t("instances.server.boundGroup")}: {groupName(spec.permissionGroupId)}
                  </p>
                </div>
                <Badge tone={statusTone(spec.status)}>
                  {t(`instances.server.statuses.${["ok", "down", "error", "disabled", "pending", "unsupported"].includes(spec.status) ? spec.status : "unknown"}`)}
                  {spec.detail && spec.status !== "pending" && spec.status !== "unsupported"
                    ? ` · ${spec.detail}`
                    : ""}
                </Badge>
                <div className="flex gap-2">
                  <Button size="sm" variant="ghost" onClick={() => openEdit(spec)}>
                    <Pencil className="h-3.5 w-3.5" />
                    {t("instances.actions.edit")}
                  </Button>
                  <Button size="sm" variant="danger" onClick={() => void remove(spec)}>
                    <Trash2 className="h-3.5 w-3.5" />
                    {t("instances.actions.remove")}
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        ) : null}

        {form ? (
          <div className="border-t border-black/5 bg-black/[0.015] px-6 py-5">
            <h3 className="mb-4 text-sm font-semibold">
              {editing ? t("instances.server.editTitle") : t("instances.server.formTitle")}
            </h3>

            <div className="mb-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
              {field(t("instances.server.kind"),
                <select
                  value={form.kind}
                  onChange={(event) => setForm({ ...form, kind: event.target.value as Kind })}
                  className={inputClass}
                >
                  {KINDS.map((kind) => (
                    <option key={kind} value={kind}>
                      {t(`instances.server.kinds.${kind}`)}
                    </option>
                  ))}
                </select>,
              )}
              {field(t("instances.server.name"),
                <input
                  value={form.name}
                  onChange={(event) => setForm({ ...form, name: event.target.value })}
                  placeholder={t("instances.server.namePlaceholder")}
                  className={inputClass}
                />,
              )}
              {(form.kind === "http" || form.kind === "ws-server") &&
                field(t("instances.server.host"),
                <input
                  value={form.host}
                  onChange={(event) => setForm({ ...form, host: event.target.value })}
                  className={inputClass}
                />,
              )}
              {(form.kind === "http" || form.kind === "ws-server") &&
                field(t("instances.server.port"),
                  <input
                    type="number"
                    value={form.port}
                    onChange={(event) => setForm({ ...form, port: Number(event.target.value) })}
                    className={inputClass}
                  />,
                )}
              {(form.kind === "http" || form.kind === "ws-server") &&
                field(t("instances.server.path"),
                  <input
                    value={form.path}
                    onChange={(event) => setForm({ ...form, path: event.target.value })}
                    placeholder={t("instances.server.pathPlaceholder")}
                    className={inputClass}
                  />,
                )}
              {field(t("instances.server.token"),
                <div className="relative">
                  <input
                    data-testid="server-token"
                    value={form.token}
                    onChange={(event) => setForm({ ...form, token: event.target.value })}
                    placeholder={t("instances.server.tokenPlaceholder")}
                    className={`${inputClass} pr-10`}
                  />
                  <button
                    type="button"
                    onClick={() => setForm({ ...form, token: generateStrongToken() })}
                    title={t("common.generateToken")}
                    aria-label={t("common.generateToken")}
                    data-testid="server-token-generate"
                    className="absolute right-1.5 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-lg text-flow-mute transition-colors hover:bg-black/5 hover:text-flow-ink"
                  >
                    <KeyRound className="h-4 w-4" />
                  </button>
                </div>,
              )}
              {field(t("instances.server.permissionGroup"),
                <select
                  data-testid="server-permission-group"
                  value={selectedGroup}
                  onChange={(event) =>
                    setForm({ ...form, permissionGroupId: event.target.value })
                  }
                  className={inputClass}
                >
                  {permissionGroups.length === 0 || selectedGroupMissing ? (
                    <option value={selectedGroup}>{selectedGroup}</option>
                  ) : null}
                  {permissionGroups.map((group) => (
                    <option key={group.id} value={group.id}>
                      {group.name}
                    </option>
                  ))}
                </select>,
              )}
              {form.kind === "ws-server" || form.kind === "ws-client"
                ? field(t("instances.server.role"),
                    <select
                      value={form.role}
                      onChange={(event) =>
                        setForm({ ...form, role: event.target.value as ServerSpecRole })
                      }
                      className={inputClass}
                    >
                      {(["Universal", "Api", "Event"] as const).map((role) => (
                        <option key={role} value={role}>
                          {t(`instances.server.roles.${role}`)}
                        </option>
                      ))}
                    </select>,
                  )
                : null}
              {field(t("instances.server.messageFormat"),
                <select
                  value={form.messageFormat || "array"}
                  onChange={(event) => setForm({ ...form, messageFormat: event.target.value })}
                  className={inputClass}
                >
                  <option value="array">{t("instances.server.formats.array")}</option>
                  <option value="string">{t("instances.server.formats.string")}</option>
                </select>,
              )}
              {form.kind === "ws-client" || form.kind === "http-client"
                ? field(t("instances.server.retrySecond"),
                    <input
                      type="number"
                      min={0}
                      value={form.retrySecond}
                      onChange={(event) =>
                        setForm({ ...form, retrySecond: Number(event.target.value) })
                      }
                      className={inputClass}
                    />,
                  )
                : null}
              {form.kind === "ws-client" || form.kind === "http-client"
                ? field(t("instances.server.targetLabel"),
                    <input
                      value={form.target}
                      onChange={(event) => setForm({ ...form, target: event.target.value })}
                      placeholder="ws://127.0.0.1:9800/"
                      className={inputClass}
                    />,
                  )
                : null}
            </div>

            <div className="mb-4 grid gap-4 rounded-xl bg-black/[0.02] p-4 sm:grid-cols-2">
              <div>
                <div className="mb-2 flex items-center gap-3">
                  <span className="text-xs font-medium text-flow-mute">
                    {t("instances.server.rateOverride")}
                  </span>
                  <Toggle
                    checked={form.rateOverrideOn}
                    label={t("instances.server.rateOverride")}
                    testId="server-rate-override"
                    onChange={(next) => setForm({ ...form, rateOverrideOn: next })}
                  />
                </div>
                {form.rateOverrideOn ? (
                  <>
                    <div className="mb-2 flex items-center gap-3">
                      <Toggle
                        checked={form.rateLimitEnabled}
                        label={t("instances.server.rateOverrideEnable")}
                        testId="server-rate-limit-enabled"
                        onChange={(next) => setForm({ ...form, rateLimitEnabled: next })}
                      />
                      <span className="text-xs text-flow-mute">
                        {form.rateLimitEnabled
                          ? rateLabel(clampRate(form.rateLimit), t)
                          : t("instances.server.rateLimitUnlimited")}
                      </span>
                    </div>
                    <RateControls
                      limit={form.rateLimit}
                      disabled={!form.rateLimitEnabled}
                      testPrefix="server-rate"
                      onChange={(next) => setForm({ ...form, rateLimit: next })}
                    />
                    <p className="mt-1 text-xs text-flow-mute">
                      {t("instances.server.rateOverrideHint")}
                    </p>
                  </>
                ) : (
                  <p className="text-xs text-flow-mute">{t("instances.server.rateOverrideHint")}</p>
                )}
              </div>
              <div>
                <div className="mb-2 flex items-center gap-3">
                  <span className="text-xs font-medium text-flow-mute">
                    {t("instances.server.concurrencyOverride")}
                  </span>
                  <Toggle
                    checked={form.concurrencyOverrideOn}
                    label={t("instances.server.concurrencyOverride")}
                    testId="server-concurrency-override"
                    onChange={(next) => setForm({ ...form, concurrencyOverrideOn: next })}
                  />
                </div>
                {form.concurrencyOverrideOn ? (
                  <>
                    <div className="mb-2 flex items-center gap-3">
                      <Toggle
                        checked={form.concurrencyEnabled}
                        label={t("instances.server.concurrencyOverrideEnable")}
                        testId="server-concurrency-enabled"
                        onChange={(next) => setForm({ ...form, concurrencyEnabled: next })}
                      />
                      <span className="text-xs text-flow-mute">
                        {form.concurrencyEnabled
                          ? withCountSuffix(t("permissions.concurrency.value"), form.concurrencyMax)
                          : t("instances.server.concurrencyUnlimited")}
                      </span>
                    </div>
                    <div className={`flex items-center gap-2 ${form.concurrencyEnabled ? "" : "opacity-50"}`}>
                      <input
                        type="range"
                        aria-label={t("instances.server.concurrencyMax")}
                        data-testid="server-concurrency-max"
                        min={SERVER_CONCURRENCY.min}
                        max={SERVER_CONCURRENCY.max}
                        step={1}
                        value={form.concurrencyMax}
                        disabled={!form.concurrencyEnabled}
                        onChange={(event) =>
                          setForm({
                            ...form,
                            concurrencyMax: clampInt(
                              Number(event.target.value),
                              SERVER_CONCURRENCY.min,
                              SERVER_CONCURRENCY.max,
                              SERVER_CONCURRENCY.fallback,
                            ),
                          })
                        }
                        className="h-2 flex-1 accent-flow-teal disabled:cursor-not-allowed"
                      />
                    </div>
                    <p className="mt-1 text-xs text-flow-mute">
                      {t("instances.server.concurrencyOverrideHint")} · {t("instances.server.concurrencyWait")}
                    </p>
                  </>
                ) : (
                  <p className="text-xs text-flow-mute">
                    {t("instances.server.concurrencyOverrideHint")}
                  </p>
                )}
              </div>
            </div>

            <div className="mb-4 flex items-center gap-3">
              <span className="text-xs font-medium text-flow-mute">
                {t("instances.server.enabled")}
              </span>
              <button
                type="button"
                onClick={(event) => {
                  event.preventDefault();
                  setForm({ ...form, enabled: !form.enabled });
                }}
                className={`relative inline-flex h-6 w-11 items-center rounded-full transition-colors ${
                  form.enabled ? "bg-flow-teal" : "bg-black/15"
                }`}
                aria-pressed={form.enabled}
              >
                <span
                  className={`inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform ${
                    form.enabled ? "translate-x-6" : "translate-x-1"
                  }`}
                />
              </button>
              <span className="text-sm">{form.enabled ? t("instances.server.on") : t("instances.server.off")}</span>
            </div>

            <p className="mb-4 text-xs text-flow-mute">
              {t("instances.server.permissionGroupHint")} · {t("instances.server.concurrencyWait")}
            </p>

            <div className="flex gap-2">
              <Button onClick={() => void save()} disabled={busy}>
                {busy ? t("common.loading") : t("common.save")}
              </Button>
              <Button variant="ghost" onClick={closeForm}>
                {t("common.cancel")}
              </Button>
            </div>
          </div>
        ) : null}
      </Card>
    </AppShell>
  );
}

type ServerSpecRole = ServerView["role"];
