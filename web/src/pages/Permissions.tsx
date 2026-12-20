import { useEffect, useMemo, useState, type ReactNode } from "react";
import { ChevronDown, Lock, Plus, Search, Trash2 } from "lucide-react";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { Badge } from "@/components/ui/Badge";
import { useToast } from "@/components/ui/Toast";
import { Toggle } from "@/components/ui/Toggle";
import { RateControls } from "@/components/permissions/RateControls";
import { EventFilterPanel } from "@/components/permissions/EventFilterPanel";
import { api } from "@/api/client";
import { errorMessage } from "@/api/errors";
import { useLocale } from "@/i18n";
import type {
  ActionPermission,
  PermissionAction,
  PermissionBindings,
  PermissionGroup,
  PermissionProtocol,
} from "@/api/types";
import {
  DEFAULT_GROUP_LIMIT,
  DEFAULT_PAGE_SIZE,
  ENDPOINT_CONCURRENCY,
  actionPermissionOf,
  clampInt,
  clampRate,
  cloneGroup,
  effectiveActionLimit,
  hasEnabledSelectable,
  isLockedAction,
  normalizeConcurrency,
  pageSlice,
  pageWindow,
  rateLabel,
  withCountSuffix,
} from "@/lib/permissions";

const EMPTY_BINDINGS: PermissionBindings = { mcpPermissionGroupId: "", serverCounts: {} };

type Tab = "mcp" | "onebot" | "event";
const TAB_ORDER: Tab[] = ["mcp", "onebot", "event"];

function defaultGroupID(protocol: PermissionProtocol): string {
  return protocol === "mcp" ? "mcp-default" : "default";
}

function protocolOf(group: PermissionGroup): PermissionProtocol {
  return group.protocol === "mcp" ? "mcp" : "onebot";
}

function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label className="block">
      <span className="mb-1 block text-xs font-medium text-flow-mute">{label}</span>
      {children}
      {hint ? <span className="mt-1 block text-xs text-flow-mute">{hint}</span> : null}
    </label>
  );
}

export default function Permissions() {
  const { t } = useLocale();
  const toast = useToast();
  const [actions, setActions] = useState<PermissionAction[]>([]);
  const [groups, setGroups] = useState<PermissionGroup[]>([]);
  const [bindings, setBindings] = useState<PermissionBindings>(EMPTY_BINDINGS);
  const [tab, setTab] = useState<Tab>("onebot");
  const [selectedByTab, setSelectedByTab] = useState<Record<string, string>>({});
  const [draft, setDraft] = useState<PermissionGroup | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [addName, setAddName] = useState("");
  const [addDesc, setAddDesc] = useState("");

  const failedText = (key: string, err: unknown) => `${t(key)}: ${errorMessage(err)}`;

  useEffect(() => {
    let alive = true;
    const load = async () => {
      try {
        const [actionReply, groupReply] = await Promise.all([
          api.permissionActions(),
          api.permissionGroups(),
        ]);
        if (!alive) return;
        setActions(actionReply.actions);
        setGroups(groupReply.groups);
        setBindings(groupReply.bindings ?? EMPTY_BINDINGS);
        const first =
          groupReply.groups.find((group) => group.id === "default") ?? groupReply.groups[0];
        if (first) {
          setSelectedByTab({ onebot: first.id });
          setDraft(cloneGroup(first));
        }
      } catch (err) {
        if (alive) toast.show(failedText("permissions.editor.loadFailed", err), "bad");
      } finally {
        if (alive) setLoading(false);
      }
    };
    void load();
    return () => {
      alive = false;
    };
  }, [t, toast]);

  const protocol: PermissionProtocol = tab === "mcp" ? "mcp" : "onebot";

  const tabGroups = useMemo(
    () => groups.filter((group) => protocolOf(group) === protocol),
    [groups, protocol],
  );

  // Switching tabs selects that unit's own default group (or its first group).
  useEffect(() => {
    if (tab === "event") return;
    const list = groups.filter((group) => protocolOf(group) === protocol);
    const picked =
      list.find((group) => group.id === selectedByTab[protocol]) ??
      list.find((group) => group.id === defaultGroupID(protocol)) ??
      list[0];
    if (!picked) {
      setDraft(null);
      return;
    }
    setSelectedByTab((current) =>
      current[protocol] === picked.id ? current : { ...current, [protocol]: picked.id },
    );
    setDraft((current) => (current && current.id === picked.id ? current : cloneGroup(picked)));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tab, protocol, groups]);

  const selectGroup = (group: PermissionGroup) => {
    setSelectedByTab((current) => ({ ...current, [protocol]: group.id }));
    setDraft(cloneGroup(group));
    setPage(1);
    setMenuOpen(false);
    // The MCP unit has exactly one endpoint; choosing a group both edits it and
    // makes it the group the MCP server uses.
    if (protocol === "mcp") void changeMCPGroup(group.id);
  };

  const persistGroup = async (
    next: PermissionGroup,
    opts?: { successKey?: string; failureKey?: string },
  ): Promise<boolean> => {
    const previous = draft;
    setDraft(next);
    setGroups((current) => current.map((group) => (group.id === next.id ? next : group)));
    try {
      const snapshot = await api.updatePermissionGroup(next.id, next);
      const saved = snapshot.group;
      setGroups((current) => current.map((group) => (group.id === saved.id ? saved : group)));
      if (snapshot.bindings) setBindings(snapshot.bindings);
      setDraft((current) => (current && current.id === saved.id ? cloneGroup(saved) : current));
      if (opts?.successKey) toast.show(t(opts.successKey));
      return true;
    } catch (err) {
      if (previous) {
        setDraft(previous);
        setGroups((current) =>
          current.map((group) => (group.id === previous.id ? previous : group)),
        );
      }
      toast.show(failedText(opts?.failureKey ?? "permissions.editor.toggleFailed", err), "bad");
      return false;
    }
  };

  const currentAction = (group: PermissionGroup, action: PermissionAction): ActionPermission =>
    actionPermissionOf(group, action);

  const updateAction = (
    action: PermissionAction,
    patch: Partial<ActionPermission>,
    immediate: boolean,
  ) => {
    if (!draft || isLockedAction(action)) return;
    const existing = currentAction(draft, action);
    const next: PermissionGroup = {
      ...draft,
      actions: { ...draft.actions, [action.name]: { ...existing, ...patch } },
    };
    if (immediate) void persistGroup(next);
    else setDraft(next);
  };

  const updateGroup = (patch: Partial<PermissionGroup>, immediate: boolean) => {
    if (!draft) return;
    const next: PermissionGroup = { ...draft, ...patch };
    if (immediate) void persistGroup(next);
    else setDraft(next);
  };

  const saveDraft = async () => {
    if (!draft) return;
    setBusy(true);
    await persistGroup(draft, {
      successKey: "permissions.editor.saved",
      failureKey: "permissions.editor.saveFailed",
    });
    setBusy(false);
  };

  const cancelDraft = () => {
    const persisted = groups.find((group) => group.id === draft?.id) ?? draft;
    if (persisted) setDraft(cloneGroup(persisted));
  };

  const closeAdd = () => {
    setAddOpen(false);
    setAddName("");
    setAddDesc("");
  };

  const submitAdd = async () => {
    const name = addName.trim();
    if (!name) {
      toast.show(t("permissions.groups.nameRequired"), "bad");
      return;
    }
    setBusy(true);
    try {
      const snapshot = await api.createPermissionGroup(name, addDesc.trim(), protocol);
      setGroups((current) => [...current, snapshot.group]);
      if (snapshot.bindings) setBindings(snapshot.bindings);
      setSelectedByTab((current) => ({ ...current, [protocol]: snapshot.group.id }));
      setDraft(cloneGroup(snapshot.group));
      toast.show(t("permissions.groups.created"));
      closeAdd();
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    } finally {
      setBusy(false);
    }
  };

  const removeGroup = async () => {
    if (!draft) return;
    const serverCount = bindings.serverCounts?.[draft.id] ?? 0;
    const mcpBound = protocol === "mcp" && bindings.mcpPermissionGroupId === draft.id;
    const totalBound = serverCount + (mcpBound ? 1 : 0);
    const prompt =
      totalBound > 0
        ? withCountSuffix(t("permissions.groups.confirmDeleteBound"), totalBound)
        : t("permissions.groups.confirmDelete").replace("{name}", draft.name);
    if (!window.confirm(prompt)) return;
    try {
      const reply = await api.deletePermissionGroup(draft.id, true);
      const remaining = groups.filter((group) => group.id !== draft.id);
      setGroups(remaining);
      if (reply.bindings) setBindings(reply.bindings);
      const nextTabGroups = remaining.filter((group) => protocolOf(group) === protocol);
      const fallback =
        nextTabGroups.find((group) => group.id === defaultGroupID(protocol)) ?? nextTabGroups[0];
      if (fallback) {
        setSelectedByTab((current) => ({ ...current, [protocol]: fallback.id }));
        setDraft(cloneGroup(fallback));
      } else {
        setDraft(null);
      }
      toast.show(t("permissions.groups.deleted"));
    } catch (err) {
      toast.show(errorMessage(err), "bad");
    }
  };

  const changeMCPGroup = async (groupID: string) => {
    const previous = bindings;
    setBindings({ ...bindings, mcpPermissionGroupId: groupID });
    try {
      const reply = await api.setMCPPermissionGroup(groupID);
      setBindings((current) => ({
        ...current,
        mcpPermissionGroupId: reply.permissionGroupId || groupID,
      }));
      toast.show(t("permissions.bindings.mcpSaved"));
    } catch (err) {
      setBindings(previous);
      toast.show(errorMessage(err), "bad");
    }
  };

  const visibleActions = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return actions;
    return actions.filter((action) => {
      const haystack = `${action.name} ${action.summary} ${action.category}`.toLowerCase();
      return haystack.includes(needle);
    });
  }, [actions, query]);

  const totalPages = Math.max(1, Math.ceil(visibleActions.length / DEFAULT_PAGE_SIZE));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pagedActions = useMemo(
    () => pageSlice(visibleActions, safePage, DEFAULT_PAGE_SIZE),
    [visibleActions, safePage],
  );

  useEffect(() => {
    setPage((current) => Math.min(Math.max(1, current), totalPages));
  }, [totalPages]);

  const noSelectable = Boolean(draft && actions.length > 0 && !hasEnabledSelectable(draft, actions));
  const groupDefaultLimit = clampRate(draft?.defaultLimit ?? DEFAULT_GROUP_LIMIT);
  const groupConcurrency = normalizeConcurrency(draft?.defaultConcurrency, ENDPOINT_CONCURRENCY);
  const canDelete = Boolean(
    draft &&
      draft.deletable &&
      !draft.builtin &&
      draft.id !== defaultGroupID(draft.protocol ?? protocol),
  );

  const unitHint =
    tab === "mcp"
      ? t("permissions.bindings.mcpHint")
      : t("permissions.bindings.onebotHint");

  return (
    <AppShell>
      <PageHeader
        title={t("permissions.title")}
        subtitle={t("permissions.subtitle")}
        action={
          tab === "event" ? undefined : (
            <Button onClick={() => setAddOpen(true)} disabled={busy} testId="group-add">
              <Plus className="h-4 w-4" />
              {t("permissions.groups.add")}
            </Button>
          )
        }
      />

      <div className="mb-5 flex flex-wrap gap-2" role="tablist">
        {TAB_ORDER.map((item) => (
          <button
            key={item}
            type="button"
            role="tab"
            aria-selected={tab === item}
            data-testid={`tab-${item}`}
            onClick={() => setTab(item)}
            className={`rounded-xl px-4 py-2 text-sm font-medium transition-colors ${
              tab === item
                ? "bg-flow-teal text-white"
                : "bg-black/[0.03] text-flow-ink/75 hover:bg-black/[0.06]"
            }`}
          >
            {t(`permissions.tabs.${item}`)}
          </button>
        ))}
      </div>

      {tab === "event" ? (
        <EventFilterPanel />
      ) : (
        <Card>
          <div className="mb-4 flex flex-wrap items-center gap-3">
            <span className="text-xs font-medium text-flow-mute">
              {tab === "mcp"
                ? t("permissions.groups.mcpTitle")
                : t("permissions.groups.title")}
            </span>
            <div className="relative">
              <button
                type="button"
                data-testid="group-menu-button"
                aria-expanded={menuOpen}
                onClick={() => setMenuOpen((open) => !open)}
                className="flex min-w-[180px] items-center justify-between gap-2 rounded-xl bg-black/[0.04] px-3 py-2 text-sm font-medium text-flow-ink hover:bg-black/[0.07]"
              >
                <span className="truncate">{draft ? draft.name : t("permissions.editor.noGroup")}</span>
                {draft?.builtin || (draft && !draft.deletable) ? (
                  <Badge tone="info">{t("permissions.groups.builtin")}</Badge>
                ) : null}
                <ChevronDown
                  className={`h-3.5 w-3.5 shrink-0 text-flow-mute transition-transform ${menuOpen ? "rotate-180" : ""}`}
                />
              </button>
              <ul
                data-testid="group-menu"
                className={`absolute left-0 z-30 mt-2 w-72 rounded-2xl border border-black/10 bg-white p-1.5 shadow-xl ${
                  menuOpen ? "" : "hidden"
                }`}
              >
                {tabGroups.length === 0 ? (
                  <li className="px-3 py-2 text-xs text-flow-mute">
                    {t("permissions.groups.none")}
                  </li>
                ) : null}
                {tabGroups.map((group) => {
                  const active = group.id === draft?.id;
                  const bound = bindings.serverCounts?.[group.id] ?? 0;
                  return (
                    <li key={group.id}>
                      <button
                        type="button"
                        onClick={() => selectGroup(group)}
                        data-testid={`group-item-${group.id}`}
                        className={`w-full rounded-xl px-3 py-2 text-left text-sm ${
                          active
                            ? "bg-flow-teal/12 text-flow-teal"
                            : "text-flow-ink/80 hover:bg-black/[0.04]"
                        }`}
                      >
                        <span className="flex items-center justify-between gap-2">
                          <span className="truncate font-medium">{group.name}</span>
                          {group.builtin || !group.deletable ? (
                            <Badge tone="info">{t("permissions.groups.builtin")}</Badge>
                          ) : null}
                        </span>
                        <span className="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-flow-mute">
                          {protocol === "mcp" ? (
                            <span>
                              {bindings.mcpPermissionGroupId === group.id
                                ? t("permissions.groups.boundMcp")
                                : t("permissions.groups.unbound")}
                            </span>
                          ) : (
                            <span>{withCountSuffix(t("permissions.groups.boundServers"), bound)}</span>
                          )}
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </div>
            <p className="text-xs text-flow-mute">{unitHint}</p>
            {loading ? <span className="text-xs text-flow-mute">…</span> : null}
          </div>

          {draft ? (
            <>
              <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-base font-semibold">
                  {tab === "mcp" ? t("permissions.editor.mcpTitle") : t("permissions.editor.title")}
                </h2>
                <div className="flex items-center gap-2">
                  {draft.builtin || !draft.deletable ? (
                    <Badge tone="info">{t("permissions.groups.notDeletable")}</Badge>
                  ) : null}
                  <Button
                    size="sm"
                    variant="danger"
                    disabled={!canDelete}
                    onClick={() => void removeGroup()}
                    testId="group-delete"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    {t("permissions.groups.deleteGroup")}
                  </Button>
                </div>
              </div>

              <div className="mb-4 grid gap-4 sm:grid-cols-2">
                <Field label={t("permissions.editor.name")}>
                  <input
                    data-testid="group-name"
                    value={draft.name}
                    onChange={(event) => setDraft({ ...draft, name: event.target.value })}
                    className="w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
                  />
                </Field>
                <Field label={t("permissions.editor.description")}>
                  <input
                    data-testid="group-description"
                    value={draft.description ?? ""}
                    onChange={(event) => setDraft({ ...draft, description: event.target.value })}
                    className="w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
                  />
                </Field>
              </div>

              <div className="mb-4 grid gap-4 rounded-xl bg-black/[0.02] p-4 sm:grid-cols-2">
                <div>
                  <div className="mb-1 flex items-center gap-3">
                    <span className="text-xs font-medium text-flow-mute">
                      {t("permissions.editor.defaultLimit")}
                    </span>
                    <Toggle
                      checked={draft.defaultLimitEnabled}
                      label={t("permissions.editor.defaultLimit")}
                      testId="group-default-limit-enabled"
                      onChange={(next) => updateGroup({ defaultLimitEnabled: next }, true)}
                    />
                    <span className="text-xs text-flow-mute">
                      {draft.defaultLimitEnabled
                        ? rateLabel(groupDefaultLimit, t)
                        : t("permissions.editor.unlimited")}
                    </span>
                  </div>
                  <RateControls
                    limit={groupDefaultLimit}
                    disabled={!draft.defaultLimitEnabled}
                    testPrefix="group-default-limit"
                    onChange={(next) => updateGroup({ defaultLimit: next }, false)}
                  />
                  <p className="mt-1 text-xs text-flow-mute">
                    {t("permissions.editor.defaultLimitHint")}
                  </p>
                </div>
                <div>
                  <div className="mb-1 flex items-center gap-3">
                    <span className="text-xs font-medium text-flow-mute">
                      {t("permissions.editor.defaultConcurrency")}
                    </span>
                    <Toggle
                      checked={groupConcurrency.enabled}
                      label={t("permissions.editor.defaultConcurrency")}
                      testId="group-default-concurrency-enabled"
                      onChange={(next) =>
                        updateGroup(
                          { defaultConcurrency: { ...groupConcurrency, enabled: next } },
                          true,
                        )
                      }
                    />
                    <span className="text-xs text-flow-mute">
                      {groupConcurrency.enabled
                        ? withCountSuffix(t("permissions.concurrency.value"), groupConcurrency.max)
                        : t("permissions.editor.unlimited")}
                    </span>
                  </div>
                  <div
                    className={`flex items-center gap-2 ${groupConcurrency.enabled ? "" : "opacity-50"}`}
                  >
                    <input
                      type="range"
                      aria-label={t("permissions.editor.defaultConcurrency")}
                      data-testid="group-default-concurrency-slider"
                      min={ENDPOINT_CONCURRENCY.min}
                      max={ENDPOINT_CONCURRENCY.max}
                      step={1}
                      value={groupConcurrency.max}
                      disabled={!groupConcurrency.enabled}
                      onChange={(event) =>
                        updateGroup(
                          {
                            defaultConcurrency: {
                              ...groupConcurrency,
                              max: clampInt(
                                Number(event.target.value),
                                ENDPOINT_CONCURRENCY.min,
                                ENDPOINT_CONCURRENCY.max,
                                ENDPOINT_CONCURRENCY.fallback,
                              ),
                            },
                          },
                          false,
                        )
                      }
                      className="h-2 flex-1 accent-flow-teal disabled:cursor-not-allowed"
                    />
                  </div>
                  <p className="mt-1 text-xs text-flow-mute">
                    {t("permissions.editor.defaultConcurrencyHint")} ·{" "}
                    {t("permissions.concurrency.waitHint")}
                  </p>
                </div>
              </div>

              <div className="mb-4 flex flex-wrap items-center gap-3">
                <div className="relative min-w-[200px] flex-1">
                  <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-flow-mute" />
                  <input
                    aria-label={t("permissions.editor.searchActions")}
                    data-testid="action-search"
                    value={query}
                    onChange={(event) => {
                      setQuery(event.target.value);
                      setPage(1);
                    }}
                    placeholder={t("permissions.editor.searchPlaceholder")}
                    className="w-full rounded-lg border border-black/10 bg-white py-2 pl-9 pr-3 text-sm outline-none focus:border-flow-teal"
                  />
                </div>
                <span className="text-xs text-flow-mute">
                  {withCountSuffix(t("permissions.editor.actionsCount"), visibleActions.length)}
                </span>
              </div>

              {noSelectable ? (
                <div
                  role="alert"
                  data-testid="permissions-empty-warning"
                  className="mb-4 rounded-xl border border-flow-clay/40 bg-flow-clay/10 px-4 py-3 text-sm text-flow-clay"
                >
                  {t("permissions.editor.noSelectableWarning")}
                </div>
              ) : null}

              <div className="overflow-x-auto">
                <table className="w-full min-w-[720px] text-left text-sm">
                  <thead>
                    <tr className="border-b border-black/5 text-xs text-flow-mute">
                      <th className="py-2 pr-3 font-medium">
                        {t("permissions.editor.columns.action")}
                      </th>
                      <th className="py-2 pr-3 font-medium">
                        {t("permissions.editor.columns.allowed")}
                      </th>
                      <th className="py-2 pr-3 font-medium">
                        {t("permissions.editor.columns.limitEnabled")}
                      </th>
                      <th className="py-2 pr-3 font-medium">
                        {t("permissions.editor.columns.limit")}
                      </th>
                      <th className="py-2 font-medium">
                        {t("permissions.editor.columns.inherit")}
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {pagedActions.map((action) => {
                      const locked = isLockedAction(action);
                      const entry = currentAction(draft, action);
                      const ownLimit = clampRate(entry.limit);
                      const effective = effectiveActionLimit(draft, action);
                      const sliderDisabled = locked || !entry.limitEnabled || entry.inheritLimit;
                      const rowClass = locked ? "bg-black/[0.02] text-flow-mute" : "";
                      return (
                        <tr
                          key={action.name}
                          data-testid={`action-row-${action.name}`}
                          data-locked={locked ? "true" : "false"}
                          className={`border-b border-black/[0.04] align-middle ${rowClass}`}
                        >
                          <td className="py-2.5 pr-3">
                            <div className="flex items-center gap-2">
                              {locked ? <Lock className="h-3.5 w-3.5 shrink-0" /> : null}
                              <div className="min-w-0">
                                <p
                                  className={`truncate font-mono text-xs ${locked ? "" : "text-flow-ink"}`}
                                >
                                  {action.name}
                                </p>
                                <p className="truncate text-xs text-flow-mute">
                                  {action.summary || action.category}
                                </p>
                              </div>
                            </div>
                          </td>
                          <td className="py-2.5 pr-3">
                            <input
                              type="checkbox"
                              data-testid={`action-enabled-${action.name}`}
                              aria-label={`${t("permissions.editor.columns.allowed")} ${action.name}`}
                              checked={locked ? true : entry.enabled}
                              disabled={locked}
                              onChange={(event) =>
                                updateAction(action, { enabled: event.target.checked }, true)
                              }
                              className="h-4 w-4 accent-flow-teal disabled:cursor-not-allowed"
                            />
                          </td>
                          <td className="py-2.5 pr-3">
                            {locked ? (
                              <span
                                data-testid={`action-limit-locked-${action.name}`}
                                className="inline-flex items-center gap-1 rounded-full bg-black/5 px-2 py-0.5 text-xs text-flow-mute"
                              >
                                {t("permissions.editor.locked")}
                              </span>
                            ) : (
                              <Toggle
                                checked={entry.limitEnabled}
                                label={`${t("permissions.editor.columns.limitEnabled")} ${action.name}`}
                                testId={`action-limit-enabled-${action.name}`}
                                onChange={(next) =>
                                  updateAction(action, { limitEnabled: next }, true)
                                }
                              />
                            )}
                          </td>
                          <td className="py-2.5 pr-3">
                            <div className="flex flex-col gap-1">
                              <RateControls
                                limit={ownLimit}
                                disabled={sliderDisabled}
                                testPrefix={`action-${action.name}`}
                                onChange={(next) => updateAction(action, { limit: next }, false)}
                              />
                              <span
                                data-testid={`action-effective-${action.name}`}
                                className="text-xs text-flow-mute"
                              >
                                {locked
                                  ? t("permissions.editor.lockedHint")
                                  : entry.inheritLimit
                                    ? t("permissions.editor.inheritOn")
                                    : t("permissions.editor.inheritOff")}
                                {locked ? "" : ` · ${rateLabel(effective, t)}`}
                              </span>
                            </div>
                          </td>
                          <td className="py-2.5">
                            {locked ? (
                              <span className="text-xs text-flow-mute">-</span>
                            ) : (
                              <Toggle
                                checked={entry.inheritLimit}
                                disabled={!entry.limitEnabled}
                                label={`${t("permissions.editor.columns.inherit")} ${action.name}`}
                                testId={`action-inherit-${action.name}`}
                                onChange={(next) =>
                                  updateAction(action, { inheritLimit: next }, true)
                                }
                              />
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
                {visibleActions.length === 0 ? (
                  <p className="py-6 text-center text-sm text-flow-mute">
                    {t("permissions.editor.noActions")}
                  </p>
                ) : null}
              </div>

              {totalPages > 1 ? (
                <nav
                  aria-label={t("permissions.pagination.label")}
                  className="mt-4 flex flex-wrap items-center justify-center gap-1.5"
                >
                  <button
                    type="button"
                    data-testid="page-prev"
                    aria-label={t("permissions.pagination.prev")}
                    disabled={safePage <= 1}
                    onClick={() => setPage((p) => Math.max(1, p - 1))}
                    className="rounded-lg px-2.5 py-1.5 text-sm text-flow-ink/75 disabled:opacity-40"
                  >
                    ‹
                  </button>
                  {pageWindow(safePage, totalPages).map((slot, index) =>
                    slot === "ellipsis" ? (
                      <span
                        key={`gap-${index}`}
                        data-testid="page-ellipsis"
                        className="px-1 text-sm text-flow-mute"
                      >
                        …
                      </span>
                    ) : (
                      <button
                        key={slot}
                        type="button"
                        data-testid={`page-${slot}`}
                        aria-current={slot === safePage ? "page" : undefined}
                        onClick={() => setPage(slot)}
                        className={`min-w-8 rounded-lg px-2.5 py-1.5 text-sm ${
                          slot === safePage
                            ? "bg-flow-teal text-white"
                            : "text-flow-ink/75 hover:bg-black/[0.05]"
                        }`}
                      >
                        {slot}
                      </button>
                    ),
                  )}
                  <button
                    type="button"
                    data-testid="page-next"
                    aria-label={t("permissions.pagination.next")}
                    disabled={safePage >= totalPages}
                    onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                    className="rounded-lg px-2.5 py-1.5 text-sm text-flow-ink/75 disabled:opacity-40"
                  >
                    ›
                  </button>
                </nav>
              ) : null}

              <div className="mt-5 flex flex-wrap items-center justify-between gap-3">
                <p className="text-xs text-flow-mute">
                  {t("permissions.editor.lockedHint")} · {t("permissions.auditNote")}
                </p>
                <div className="flex gap-2">
                  <Button variant="ghost" onClick={cancelDraft} testId="group-cancel">
                    {t("permissions.editor.cancel")}
                  </Button>
                  <Button onClick={() => void saveDraft()} disabled={busy} testId="group-save">
                    {busy ? t("permissions.editor.saving") : t("permissions.editor.save")}
                  </Button>
                </div>
              </div>
            </>
          ) : (
            <p className="text-sm text-flow-mute">{t("permissions.editor.noGroup")}</p>
          )}
        </Card>
      )}

      {addOpen ? (
        <div
          data-testid="group-add-modal"
          className="fixed inset-0 z-50 grid place-items-center bg-black/30 p-4"
          onClick={closeAdd}
        >
          <div
            role="dialog"
            aria-modal="true"
            className="w-full max-w-sm rounded-2xl bg-white p-5 shadow-xl"
            onClick={(event) => event.stopPropagation()}
          >
            <h2 className="mb-3 text-base font-semibold">{t("permissions.groups.addTitle")}</h2>
            <Field label={t("permissions.editor.name")}>
              <input
                data-testid="group-add-name"
                value={addName}
                autoFocus
                onChange={(event) => setAddName(event.target.value)}
                className="w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
              />
            </Field>
            <div className="mt-3">
              <Field label={t("permissions.editor.description")}>
                <input
                  data-testid="group-add-description"
                  value={addDesc}
                  onChange={(event) => setAddDesc(event.target.value)}
                  className="w-full rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
                />
              </Field>
            </div>
            <div className="mt-4 flex justify-end gap-2">
              <Button variant="ghost" onClick={closeAdd} testId="group-add-cancel">
                {t("permissions.groups.cancel")}
              </Button>
              <Button onClick={() => void submitAdd()} disabled={busy} testId="group-add-submit">
                {t("permissions.groups.confirm")}
              </Button>
            </div>
          </div>
        </div>
      ) : null}
    </AppShell>
  );
}
