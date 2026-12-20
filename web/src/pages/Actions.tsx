import { useCallback, useEffect, useMemo, useState } from "react";
import { Send } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card, CardTitle } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { Badge } from "@/components/ui/Badge";
import { useToast } from "@/components/ui/Toast";
import { api, ApiError } from "@/api/client";
import { useLocale } from "@/i18n";
import { usePolling } from "@/hooks/usePolling";
import { resolveInstanceId, useInstanceScope } from "@/hooks/useInstanceScope";
import type { ActionEnvelope, StateView } from "@/api/types";
import type { ActionDoc, ActionParam } from "@/api/actionDoc";

const TEMPLATES: Record<string, Record<string, unknown>> = {
  get_login_info: { action: "get_login_info" },
  get_friend_list: { action: "get_friend_list" },
  get_group_list: { action: "get_group_list" },
  get_version_info: { action: "get_version_info" },
  send_private_msg: {
    action: "send_private_msg",
    params: { user_id: 0, message: [{ type: "text", data: { text: "" } }] },
  },
  send_group_msg: {
    action: "send_group_msg",
    params: { group_id: 0, message: [{ type: "text", data: { text: "" } }] },
  },
  send_like: { action: "send_like", params: { user_id: 0, times: 1 } },
  send_poke: { action: "send_poke", params: { user_id: 0 } },
};

// placeholderFor gives a body value that matches the declared parameter type.
function placeholderFor(p: ActionParam): unknown {
  const t = (p.type || "").toLowerCase();
  if (t.includes("int") || t === "number") return 0;
  if (t.includes("bool")) return false;
  if (t.includes("array")) return [];
  if (t.includes("string|array") || t.includes("array|string")) {
    return [{ type: "text", data: { text: "" } }];
  }
  if (t.includes("object")) return {};
  return "";
}

// templateFromDoc builds a full request body from the action's own parameter
// list, so a debugger does not have to guess field names.
function templateFromDoc(doc: ActionDoc): Record<string, unknown> | null {
  if (!doc.params || doc.params.length === 0) return null;
  const params: Record<string, unknown> = {};
  for (const p of doc.params) params[p.name] = placeholderFor(p);
  return { action: doc.name, params };
}

export default function Actions() {
  const { t } = useLocale();
  const toast = useToast();
  const { instanceId, setInstanceId } = useInstanceScope();
  const [docs, setDocs] = useState<ActionDoc[]>([]);
  const [names, setNames] = useState<string[]>([]);
  const [selected, setSelected] = useState("");
  const [body, setBody] = useState("");
  const [reply, setReply] = useState<ActionEnvelope | null>(null);
  const [raw, setRaw] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [elapsed, setElapsed] = useState<number | null>(null);

  const loadState = useCallback(() => api.state(), []);
  const state = usePolling<StateView>(loadState, 2000);
  const instances = state.data?.instances ?? [];
  const scopedId = resolveInstanceId(instanceId, instances);

  useEffect(() => {
    if (!scopedId) return;
    void api
      .actionNames(scopedId)
      .then((res) => {
        setDocs(res.docs ?? []);
        setNames(res.actions ?? []);
      })
      .catch(() => setDocs([]));
  }, [scopedId]);

  const current = useMemo(
    () => docs.find((d) => d.name === selected) ?? null,
    [docs, selected],
  );

  const pick = (name: string) => {
    setSelected(name);
    const doc = docs.find((d) => d.name === name);
    const template =
      (doc ? templateFromDoc(doc) : null) ?? TEMPLATES[name] ?? { action: name };
    setBody(JSON.stringify(template, null, 2));
    setError(null);
  };

  const send = useCallback(async () => {
    if (!selected) {
      setError(t("actions.unknownAction"));
      return;
    }
    let payload: unknown;
    try {
      payload = JSON.parse(body);
    } catch {
      setError(t("actions.invalidJson"));
      return;
    }
    setBusy(true);
    setError(null);
    const started = performance.now();
    try {
      const result = await api.runAction(scopedId, payload);
      setReply(result);
      setRaw(JSON.stringify(result, null, 2));
      setElapsed(Math.round(performance.now() - started));
    } catch (err) {
      const message = err instanceof ApiError ? err.message : String(err);
      setError(message);
      setReply(null);
      setRaw("");
      toast.show(message, "bad");
    } finally {
      setBusy(false);
    }
  }, [body, selected, t, toast, scopedId]);

  const kindLabel = (kind: ActionDoc["type"]) =>
    kind === "onebot" ? t("actions.kindOneBot") : t("actions.kindBf");

  return (
    <AppShell>
      <PageHeader title={t("actions.title")} subtitle={t("actions.subtitle")} />

      {instances.length > 1 ? (
        <div className="mb-5 flex flex-wrap gap-2" role="tablist">
          {instances.map((inst) => (
            <button
              key={inst.id}
              type="button"
              role="tab"
              aria-selected={inst.id === scopedId}
              data-testid={`actions-instance-${inst.id}`}
              onClick={() => setInstanceId(inst.id)}
              className={`rounded-xl px-4 py-2 text-sm font-medium transition-colors ${
                inst.id === scopedId
                  ? "bg-flow-teal text-white"
                  : "bg-black/[0.03] text-flow-ink/75 hover:bg-black/[0.06]"
              }`}
            >
              {inst.nickname || String(inst.uin || inst.id)}
            </button>
          ))}
        </div>
      ) : null}

      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardTitle title={t("actions.request")} />
          <select
            value={selected}
            onChange={(event) => pick(event.target.value)}
            className="mb-3 w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none"
          >
            <option value="">{t("actions.templatePlaceholder")}</option>
            {docs.length > 0
              ? docs.map((doc) => (
                  <option key={doc.name} value={doc.name}>
                    {`${doc.name} · ${kindLabel(doc.type)}`}
                  </option>
                ))
              : names.map((name) => (
                  <option key={name} value={name}>
                    {name}
                  </option>
                ))}
          </select>

          {current ? (
            <div className="mb-4 rounded-lg bg-black/[0.03] px-3 py-2 text-xs text-flow-ink/75">
              <div className="mb-1 flex flex-wrap items-center gap-2">
                <Badge tone={current.type === "onebot" ? "ok" : "warn"}>
                  {kindLabel(current.type)}
                </Badge>
                {current.category ? <span>{current.category}</span> : null}
              </div>
              {current.summary ? <p>{current.summary}</p> : null}
              {current.params?.length ? (
                <ul className="mt-2 space-y-1 font-mono">
                  {current.params.map((p) => (
                    <li key={p.name}>
                      {`${p.name}: ${p.type}${p.required ? " *" : ""}`}
                      {p.desc ? ` — ${p.desc}` : ""}
                    </li>
                  ))}
                </ul>
              ) : null}
            </div>
          ) : null}

          <textarea
            value={body}
            onChange={(event) => setBody(event.target.value)}
            rows={14}
            spellCheck={false}
            className="mb-4 w-full rounded-xl border border-black/10 bg-white px-3 py-3 font-mono text-xs outline-none focus:border-flow-teal"
          />

          {error ? <p className="mb-3 text-sm text-flow-clay">{error}</p> : null}

          <Button onClick={() => void send()} disabled={busy}>
            <Send className="h-4 w-4" />
            {busy ? t("actions.sending") : t("actions.send")}
          </Button>
        </Card>

        <Card>
          <div className="mb-4 flex items-center justify-between">
            <h2 className="text-base font-semibold">{t("actions.response")}</h2>
            {reply ? (
              <div className="flex items-center gap-2">
                <Badge tone={reply.status === "ok" ? "ok" : "bad"}>
                  {t("actions.retcode")} {reply.retcode}
                </Badge>
                {elapsed !== null ? (
                  <span className="text-xs text-flow-mute">
                    {t("actions.elapsed")} {elapsed}ms
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>

          {reply?.wording ? (
            <p className="mb-3 rounded-lg bg-flow-clay/10 px-3 py-2 text-xs text-flow-clay">
              {reply.wording}
            </p>
          ) : null}

          {raw ? (
            <pre className="max-h-[46vh] overflow-auto rounded-xl bg-black/[0.03] p-4 font-mono text-xs text-flow-ink/85">
              {raw}
            </pre>
          ) : (
            <p className="py-10 text-center text-sm text-flow-mute">{t("actions.responseEmpty")}</p>
          )}
        </Card>
      </div>
    </AppShell>
  );
}
