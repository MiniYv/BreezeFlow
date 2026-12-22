import { useCallback, useEffect, useMemo, useState } from "react";
import { Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { Badge } from "@/components/ui/Badge";
import { Toggle } from "@/components/ui/Toggle";
import { useToast } from "@/components/ui/Toast";
import { api } from "@/api/client";
import { errorMessage } from "@/api/errors";
import { useLocale } from "@/i18n";
import { instanceDisplayName, useInstanceDirectory } from "@/hooks/useInstanceDirectory";
import type { EventFilterEntry, EventFilterKind, EventFilterState } from "@/api/types";

type KindFilter = "all" | EventFilterKind;

const EMPTY: EventFilterState = { enabled: false, mode: "blacklist", entries: [] };

function avatarSrc(entry: EventFilterEntry): string {
  const kind = entry.kind === "group" ? "group" : "private";
  return `/api/qq/avatar/${entry.uin}?kind=${kind}`;
}

export function EventFilterPanel() {
  const { t } = useLocale();
  const toast = useToast();
  const [state, setState] = useState<EventFilterState>(EMPTY);
  const [kindFilter, setKindFilter] = useState<KindFilter>("all");
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [addKind, setAddKind] = useState<EventFilterKind>("private");
  const [addRaw, setAddRaw] = useState("");
  const [rename, setRename] = useState<EventFilterEntry | null>(null);
  const [renameValue, setRenameValue] = useState("");
  // 0 = every QQ account (global entries); otherwise one account's own UIN.
  const [account, setAccount] = useState(0);
  const { instances } = useInstanceDirectory();

  const load = useCallback(async () => {
    try {
      const next = await api.eventFilter();
      setState(next);
    } catch (err) {
      toast.show(`${t("permissions.eventFilter.loadFailed")}: ${errorMessage(err)}`, "bad");
    } finally {
      setLoading(false);
    }
  }, [t, toast]);

  useEffect(() => {
    void load();
  }, [load]);

  const entries = useMemo(
    () =>
      state.entries.filter(
        (e) => (e.account ?? 0) === account && (kindFilter === "all" || e.kind === kindFilter),
      ),
    [state.entries, kindFilter, account],
  );

  const setEnabled = async (next: boolean) => {
    const previous = state;
    setState({ ...state, enabled: next });
    try {
      setState(await api.setEventFilter({ enabled: next }));
    } catch (err) {
      setState(previous);
      toast.show(errorMessage(err), "bad");
    }
  };

  const setMode = async (next: EventFilterState["mode"]) => {
    if (next === "whitelist" && state.entries.length === 0) {
      if (!window.confirm(t("permissions.eventFilter.whitelistEmptyConfirm"))) return;
    }
    const previous = state;
    setState({ ...state, mode: next });
    try {
      setState(await api.setEventFilter({ mode: next }));
      toast.show(t("permissions.eventFilter.modeSaved"));
    } catch (err) {
      setState(previous);
      toast.show(errorMessage(err), "bad");
    }
  };

  const submitAdd = async () => {
    const raw = addRaw.trim();
    if (!raw) {
      toast.show(t("permissions.eventFilter.emptyInput"), "bad");
      return;
    }
    setBusy(true);
    try {
      const reply = await api.addEventFilterEntries(addKind, raw, account);
      setState(reply.filter);
      const parts: string[] = [t("permissions.eventFilter.added")];
      if (reply.skipped?.length) parts.push(`skipped ${reply.skipped.length}`);
      if (reply.invalid?.length) parts.push(`invalid ${reply.invalid.join(",")}`);
      toast.show(parts.join(" · "));
      setAddOpen(false);
      setAddRaw("");
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    } finally {
      setBusy(false);
    }
  };

  const submitRename = async () => {
    if (!rename) return;
    setBusy(true);
    try {
      setState(
        await api.renameEventFilterEntry(rename.kind, rename.uin, renameValue.trim(), account),
      );
      toast.show(t("permissions.eventFilter.renamed"));
      setRename(null);
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    } finally {
      setBusy(false);
    }
  };

  const removeEntry = async (entry: EventFilterEntry) => {
    try {
      setState(await api.deleteEventFilterEntry(entry.kind, entry.uin, entry.account ?? 0));
      toast.show(t("permissions.eventFilter.deleted"));
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    }
  };

  const refreshAll = async () => {
    setRefreshing(true);
    try {
      const reply = await api.refreshEventFilter();
      setState(reply.filter);
      toast.show(`refreshed ${reply.refreshed}`);
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    } finally {
      setRefreshing(false);
    }
  };

  return (
    <Card>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 className="text-base font-semibold">{t("permissions.eventFilter.title")}</h2>
          <Toggle
            checked={state.enabled}
            label={t("permissions.eventFilter.enable")}
            testId="event-filter-enabled"
            onChange={(next) => void setEnabled(next)}
          />
          <span className="text-xs text-flow-mute">
            {state.enabled
              ? t("permissions.eventFilter.on")
              : t("permissions.eventFilter.off")}
          </span>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button
            size="sm"
            variant="ghost"
            onClick={() => void refreshAll()}
            disabled={refreshing}
            testId="event-filter-refresh"
          >
            <RefreshCw className="h-3.5 w-3.5" />
            {t("permissions.eventFilter.refresh")}
          </Button>
          <Button size="sm" onClick={() => setAddOpen(true)} testId="event-filter-add">
            <Plus className="h-3.5 w-3.5" />
            {t("permissions.eventFilter.add")}
          </Button>
        </div>
      </div>

      <div className="mb-4 flex flex-wrap items-center gap-3">
        <div className="flex gap-1.5">
          {(["blacklist", "whitelist"] as const).map((mode) => (
            <button
              key={mode}
              type="button"
              data-testid={`event-filter-mode-${mode}`}
              onClick={() => void setMode(mode)}
              className={`rounded-lg px-3 py-1.5 text-sm ${
                state.mode === mode
                  ? "bg-flow-teal text-white"
                  : "bg-black/[0.03] text-flow-ink/75 hover:bg-black/[0.06]"
              }`}
            >
              {mode === "blacklist"
                ? t("permissions.eventFilter.modeBlacklist")
                : t("permissions.eventFilter.modeWhitelist")}
            </button>
          ))}
        </div>
        <select
          data-testid="event-filter-account"
          aria-label={t("permissions.eventFilter.account")}
          value={String(account)}
          onChange={(event) => setAccount(Number(event.target.value) || 0)}
          className="rounded-lg border border-black/10 bg-white px-3 py-1.5 text-sm outline-none focus:border-flow-teal"
        >
          <option value="0">{t("permissions.eventFilter.accountAll")}</option>
          {instances
            .filter((inst) => inst.uin > 0)
            .map((inst) => (
              <option key={inst.id} value={String(inst.uin)}>
                {instanceDisplayName(inst)} ({inst.uin})
              </option>
            ))}
        </select>
        <select
          data-testid="event-filter-kind-filter"
          aria-label={t("permissions.eventFilter.filter")}
          value={kindFilter}
          onChange={(event) => setKindFilter(event.target.value as KindFilter)}
          className="rounded-lg border border-black/10 bg-white px-3 py-1.5 text-sm outline-none focus:border-flow-teal"
        >
          <option value="all">{t("permissions.eventFilter.filterAll")}</option>
          <option value="private">{t("permissions.eventFilter.kindPrivate")}</option>
          <option value="group">{t("permissions.eventFilter.kindGroup")}</option>
        </select>
        <p className="text-xs text-flow-mute">{t("permissions.eventFilter.hint")}</p>
      </div>

      {entries.length === 0 && !loading ? (
        <p className="py-6 text-center text-sm text-flow-mute">
          {t("permissions.eventFilter.none")}
        </p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {entries.map((entry) => (
            <li
              key={`${entry.kind}-${entry.uin}`}
              data-testid={`event-filter-entry-${entry.kind}-${entry.uin}`}
              className="flex items-center gap-3 rounded-xl bg-black/[0.02] px-3 py-2"
            >
              <img
                src={avatarSrc(entry)}
                alt=""
                className="h-8 w-8 shrink-0 rounded-full bg-black/5 object-cover"
                onError={(event) => {
                  (event.currentTarget as HTMLImageElement).style.visibility = "hidden";
                }}
              />
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium">
                  {entry.name || t("permissions.eventFilter.unnamed")}
                </p>
                <p className="text-xs text-flow-mute">
                  <span className="font-mono">{entry.uin}</span>
                  {" · "}
                  {entry.kind === "group"
                    ? t("permissions.eventFilter.kindGroup")
                    : t("permissions.eventFilter.kindPrivate")}
                </p>
              </div>
              {entry.nameSource === "manual" ? (
                <Badge tone="info">{t("permissions.eventFilter.manual")}</Badge>
              ) : null}
              <button
                type="button"
                data-testid={`event-filter-rename-${entry.kind}-${entry.uin}`}
                aria-label={t("permissions.eventFilter.rename")}
                onClick={() => {
                  setRename(entry);
                  setRenameValue(entry.name ?? "");
                }}
                className="rounded-lg p-1.5 text-flow-mute hover:bg-black/5 hover:text-flow-ink"
              >
                <Pencil className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                data-testid={`event-filter-delete-${entry.kind}-${entry.uin}`}
                aria-label={t("permissions.eventFilter.delete")}
                onClick={() => void removeEntry(entry)}
                className="rounded-lg p-1.5 text-flow-mute hover:bg-black/5 hover:text-flow-clay"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </li>
          ))}
        </ul>
      )}

      {addOpen ? (
        <div
          data-testid="event-filter-add-modal"
          className="fixed inset-0 z-50 grid place-items-center bg-black/30 p-4"
          onClick={() => setAddOpen(false)}
        >
          <div
            role="dialog"
            aria-modal="true"
            className="w-full max-w-sm rounded-2xl bg-white p-5 shadow-xl"
            onClick={(event) => event.stopPropagation()}
          >
            <h2 className="mb-3 text-base font-semibold">{t("permissions.eventFilter.addTitle")}</h2>
            <label className="mb-1 block text-xs font-medium text-flow-mute">
              {t("permissions.eventFilter.kind")}
            </label>
            <select
              data-testid="event-filter-add-kind"
              value={addKind}
              onChange={(event) => setAddKind(event.target.value as EventFilterKind)}
              className="mb-3 w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
            >
              <option value="private">{t("permissions.eventFilter.kindPrivate")}</option>
              <option value="group">{t("permissions.eventFilter.kindGroup")}</option>
            </select>
            <label className="mb-1 block text-xs font-medium text-flow-mute">
              {t("permissions.eventFilter.uins")}
            </label>
            <textarea
              data-testid="event-filter-add-uins"
              value={addRaw}
              rows={3}
              onChange={(event) => setAddRaw(event.target.value)}
              placeholder={t("permissions.eventFilter.uinsPlaceholder")}
              className="w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
            />
            <div className="mt-4 flex justify-end gap-2">
              <Button variant="ghost" onClick={() => setAddOpen(false)} testId="event-filter-add-cancel">
                {t("permissions.groups.cancel")}
              </Button>
              <Button onClick={() => void submitAdd()} disabled={busy} testId="event-filter-add-submit">
                {t("permissions.groups.confirm")}
              </Button>
            </div>
          </div>
        </div>
      ) : null}

      {rename ? (
        <div
          data-testid="event-filter-rename-modal"
          className="fixed inset-0 z-50 grid place-items-center bg-black/30 p-4"
          onClick={() => setRename(null)}
        >
          <div
            role="dialog"
            aria-modal="true"
            className="w-full max-w-sm rounded-2xl bg-white p-5 shadow-xl"
            onClick={(event) => event.stopPropagation()}
          >
            <h2 className="mb-3 text-base font-semibold">{t("permissions.eventFilter.renameTitle")}</h2>
            <input
              data-testid="event-filter-rename-input"
              value={renameValue}
              autoFocus
              onChange={(event) => setRenameValue(event.target.value)}
              className="w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
            />
            <div className="mt-4 flex justify-end gap-2">
              <Button variant="ghost" onClick={() => setRename(null)} testId="event-filter-rename-cancel">
                {t("permissions.groups.cancel")}
              </Button>
              <Button
                onClick={() => void submitRename()}
                disabled={busy}
                testId="event-filter-rename-submit"
              >
                {t("permissions.groups.confirm")}
              </Button>
            </div>
          </div>
        </div>
      ) : null}
    </Card>
  );
}
