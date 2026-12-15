import { useCallback, useState } from "react";
import { Pencil, Plus, Power, RotateCcw, Trash2 } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { Badge, Dot } from "@/components/ui/Badge";
import { useToast } from "@/components/ui/Toast";
import { api } from "@/api/client";
import { useLocale } from "@/i18n";
import { usePolling } from "@/hooks/usePolling";
import type { InstanceView, ServerSpec, ServerView } from "@/api/types";

const KINDS = ["http", "ws-server", "milky", "ws-client", "http-client"] as const;
type Kind = (typeof KINDS)[number];

const blank = (): ServerSpec => ({
  id: "",
  kind: "http",
  role: "Universal",
  name: "",
  host: "127.0.0.1",
  port: 3000,
  path: "/",
  token: "",
  suffix: "",
  enabled: false,
  target: "",
  retrySecond: 0,
  messageFormat: "array",
  report: false,
  reportUrl: "",
  maxPayload: 1048576,
  maxBody: 4194304,
});

function statusTone(status: string): "ok" | "bad" | "warn" | "mute" {
  if (status === "ok") return "ok";
  if (status === "error") return "bad";
  if (status === "pending") return "warn";
  return "mute";
}

export default function Instances() {
  const { t } = useLocale();
  const toast = useToast();
  const [form, setForm] = useState<ServerSpec | null>(null);
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);

  const loadInstances = useCallback(async () => (await api.instances()).instances, []);
  const instPoll = usePolling<InstanceView[]>(loadInstances, 2500);
  const rows = instPoll.data ?? [];
  const instance = rows[0];

  const loadServers = useCallback(
    async () => (instance ? (await api.servers(instance.id)).servers : []),
    [instance?.id],
  );
  const srvPoll = usePolling<ServerView[]>(loadServers, 2500);
  const servers = srvPoll.data ?? [];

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
    setForm({ ...blank(), port: freePort() });
  };

  const openEdit = (spec: ServerView) => {
    setEditing(true);
    setForm({ ...spec });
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
      if (editing) await api.updateServer(instance.id, form.id, form);
      else await api.createServer(instance.id, form);
      toast.show(editing ? t("instances.updated") : t("instances.added"));
      closeForm();
      srvPoll.reload();
    } catch (err) {
      toast.show(String(err), "bad");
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
      toast.show(String(err), "bad");
    }
  };

  const toggle = async (row: InstanceView) => {
    if (row.enabled && !window.confirm(t("instances.confirmDisable"))) return;
    try {
      await api.patchInstance(row.id, { enabled: !row.enabled });
      toast.show(t("instances.updated"));
      instPoll.reload();
    } catch (err) {
      toast.show(String(err), "bad");
    }
  };

  const restart = async (row: InstanceView) => {
    try {
      await api.restartInstance(row.id);
      toast.show(t("instances.restarted"));
      instPoll.reload();
    } catch (err) {
      toast.show(String(err), "bad");
    }
  };

  const field = (label: string, node: React.ReactNode) => (
    <label className="block">
      <span className="mb-1 block text-xs font-medium text-flow-mute">{label}</span>
      {node}
    </label>
  );

  const inputClass =
    "w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal";

  return (
    <AppShell>
      <PageHeader title={t("instances.title")} subtitle={t("instances.subtitle")} />

      <div className="mb-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        {rows.map((row) => (
          <Card key={row.id}>
            <div className="mb-3 flex items-center justify-between">
              <span className="font-mono text-xs text-flow-mute">{row.id}</span>
              <Badge tone={row.online ? "ok" : "mute"}>
                <Dot tone={row.online ? "ok" : "mute"} />
                {row.online ? t("common.status.online") : t("common.status.offline")}
              </Badge>
            </div>
            <p className="font-medium">{row.uin || "-"}</p>
            <p className="mb-4 text-xs text-flow-mute">{row.nickname}</p>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="ghost" onClick={() => void restart(row)}>
                <RotateCcw className="h-3.5 w-3.5" />
                {t("instances.actions.restart")}
              </Button>
              <Button
                size="sm"
                variant={row.enabled ? "danger" : "subtle"}
                onClick={() => void toggle(row)}
              >
                <Power className="h-3.5 w-3.5" />
                {row.enabled ? t("instances.actions.disable") : t("instances.actions.enable")}
              </Button>
            </div>
          </Card>
        ))}
      </div>

      <Card padded={false}>
        <div className="flex items-center justify-between border-b border-black/5 px-6 py-4">
          <div>
            <h2 className="text-base font-semibold">{t("instances.server.title")}</h2>
            <p className="text-xs text-flow-mute">{t("instances.server.hint")}</p>
          </div>
          <Button size="sm" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            {t("instances.actions.add")}
          </Button>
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
                </div>
                <Badge tone={statusTone(spec.status)}>
                  {spec.status}
                  {spec.detail ? ` · ${spec.detail}` : ""}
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
                <input
                  value={form.token}
                  onChange={(event) => setForm({ ...form, token: event.target.value })}
                  placeholder={t("instances.server.tokenPlaceholder")}
                  className={inputClass}
                />,
              )}
              {form.kind === "ws-server" || form.kind === "ws-client"
                ? field(t("instances.server.role"),
                    <select
                      value={form.role}
                      onChange={(event) =>
                        setForm({ ...form, role: event.target.value as ServerSpec["role"] })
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
