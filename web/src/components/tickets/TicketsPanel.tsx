import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Plus, Search } from "lucide-react";
import { Badge } from "@/components/ui/Badge";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { formatBeijingTime, shortId, toDate } from "@/lib/communityTime";
import { readTicketIndex, upsertTicketIndex, type TicketIndexEntry } from "@/lib/communityCache";
import { ticketsApi } from "@/api/tickets";
import type { Ticket, TicketCategory, TicketSubmitReply } from "@/api/communityTypes";
import { TicketForm } from "./TicketForm";
import { TicketThread } from "./TicketThread";

type Mode = "empty" | "form" | "detail";

const FILTERS = ["all", "open", "replied", "closed"] as const;
const KNOWN_STATUS = new Set(["open", "replied", "closed"]);

const INPUT_CLASS =
  "w-full rounded-xl border border-black/10 bg-white px-3 py-2 text-sm text-flow-ink outline-none focus:border-flow-teal focus:ring-2 focus:ring-flow-teal/20";

function toMillis(value: unknown): number {
  const date = toDate(value as number | string | null | undefined);
  return date ? date.getTime() : Date.now();
}

function entryFromTicket(ticket: Ticket): Omit<TicketIndexEntry, "updatedAt"> {
  return {
    id: ticket.id,
    title: ticket.title,
    category: ticket.category,
    status: ticket.status,
    createdAt: toMillis(ticket.created_at),
  };
}

function statusTone(status: string): "ok" | "warn" | "mute" {
  if (status === "replied") return "ok";
  if (status === "closed") return "mute";
  return "warn";
}

export function TicketsPanel() {
  const { t } = useLocale();
  const [index, setIndex] = useState<TicketIndexEntry[]>(() => readTicketIndex());
  const [mode, setMode] = useState<Mode>("empty");
  const [selectedId, setSelectedId] = useState("");
  const [filter, setFilter] = useState<string>("all");
  const [query, setQuery] = useState("");
  const [lookupError, setLookupError] = useState("");
  const [looking, setLooking] = useState(false);

  const filtered = useMemo(
    () => index.filter((entry) => filter === "all" || entry.status === filter),
    [index, filter],
  );

  // Pull the current state of locally known tickets on mount and whenever the
  // tab becomes visible again. Replies therefore appear without a restart and
  // without depending on a push event arriving.
  const syncing = useRef(false);
  const syncTickets = useCallback(async () => {
    if (syncing.current) return;
    const entries = readTicketIndex();
    if (entries.length === 0) return;
    syncing.current = true;
    try {
      const queue = entries.slice(0, 100);
      let cursor = 0;
      const worker = async () => {
        while (cursor < queue.length) {
          const item = queue[cursor];
          cursor += 1;
          try {
            const ticket = await ticketsApi.get(item.id);
            const next = entryFromTicket(ticket);
            setIndex(upsertTicketIndex({ ...next, updatedAt: toMillis(ticket.updated_at ?? ticket.created_at) }));
          } catch {
            // Keep the cached row when the server cannot answer.
          }
        }
      };
      await Promise.all([worker(), worker(), worker()]);
    } finally {
      syncing.current = false;
    }
  }, []);

  useEffect(() => {
    void syncTickets();
    const onVisible = () => {
      if (document.visibilityState === "visible") void syncTickets();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [syncTickets]);

  const record = (entry: Omit<TicketIndexEntry, "updatedAt"> & { updatedAt?: number }) => {
    setIndex(upsertTicketIndex(entry));
  };

  const openTicket = (id: string) => {
    setSelectedId(id);
    setMode("detail");
  };

  const startNew = () => {
    setSelectedId("");
    setMode("form");
  };

  const lookup = async () => {
    const id = query.trim();
    if (!id) return;
    setLookupError("");
    setLooking(true);
    try {
      const ticket = await ticketsApi.get(id);
      const entry = entryFromTicket(ticket);
      record({ ...entry, updatedAt: toMillis(ticket.updated_at ?? ticket.created_at) });
      openTicket(ticket.id);
    } catch (err) {
      setLookupError(err instanceof Error && err.message ? err.message : t("tickets.lookupFailed"));
    } finally {
      setLooking(false);
    }
  };

  const onCreated = (result: TicketSubmitReply, meta: { title: string; category: TicketCategory }) => {
    record({
      id: result.id,
      title: meta.title,
      category: meta.category,
      status: result.status,
      createdAt: toMillis(result.created_at),
    });
  };

  const onThreadLoaded = (ticket: Ticket) => {
    record(entryFromTicket(ticket));
  };

  const statusLabel = (status: string): string =>
    KNOWN_STATUS.has(status) ? t(`tickets.status.${status}`) : status;

  return (
    <div data-testid="tickets-panel" className="grid gap-6 lg:grid-cols-[320px_minmax(0,1fr)]">
      <aside className="space-y-4">
        <section className="rounded-2xl border border-black/5 bg-white/90 p-4 shadow-sm">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-flow-ink">{t("tickets.myTickets")}</h2>
            <Button size="sm" onClick={startNew} testId="tickets-new">
              <Plus className="h-3.5 w-3.5" />
              {t("tickets.newTicket")}
            </Button>
          </div>

          <div className="mt-3">
            <label htmlFor="tickets-filter" className="mb-1 block text-[11px] text-flow-mute">
              {t("tickets.filterLabel")}
            </label>
            <select
              id="tickets-filter"
              data-testid="tickets-filter"
              className={INPUT_CLASS}
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
            >
              {FILTERS.map((item) => (
                <option key={item} value={item}>
                  {t(`tickets.filter.${item}`)}
                </option>
              ))}
            </select>
          </div>

          {filtered.length === 0 ? (
            <p className="mt-3 text-xs leading-relaxed text-flow-mute">{t("tickets.listEmpty")}</p>
          ) : (
            <ul className="mt-3 space-y-1.5">
              {filtered.map((entry) => (
                <li key={entry.id}>
                  <button
                    type="button"
                    data-testid={`ticket-list-item-${entry.id}`}
                    onClick={() => openTicket(entry.id)}
                    className={`flex w-full flex-col gap-1 rounded-xl border px-3 py-2 text-left transition-colors ${
                      selectedId === entry.id && mode === "detail"
                        ? "border-flow-teal/30 bg-flow-teal/8"
                        : "border-black/5 hover:bg-black/[0.03]"
                    }`}
                  >
                    <span className="flex items-center justify-between gap-2">
                      <span className="truncate text-sm text-flow-ink">{entry.title}</span>
                      <Badge tone={statusTone(entry.status)}>{statusLabel(entry.status)}</Badge>
                    </span>
                    <span className="flex items-center justify-between gap-2 font-mono text-[10px] text-flow-mute">
                      <span>{shortId(entry.id)}</span>
                      <span>{formatBeijingTime(Math.floor(entry.updatedAt / 1000))}</span>
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </section>

        <section className="rounded-2xl border border-black/5 bg-white/90 p-4 shadow-sm">
          <label htmlFor="ticket-lookup-input" className="mb-1 block text-xs text-flow-mute">
            {t("tickets.lookupLabel")}
          </label>
          <div className="flex gap-2">
            <input
              id="ticket-lookup-input"
              data-testid="ticket-lookup-input"
              className={INPUT_CLASS}
              placeholder={t("tickets.lookupPlaceholder")}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
            <Button
              variant="ghost"
              size="sm"
              disabled={looking || !query.trim()}
              onClick={() => void lookup()}
              testId="ticket-lookup-submit"
            >
              <Search className="h-3.5 w-3.5" />
              {t("tickets.lookupButton")}
            </Button>
          </div>
          {lookupError ? (
            <p role="alert" data-testid="ticket-lookup-error" className="mt-2 text-xs text-red-700">
              {lookupError}
            </p>
          ) : null}
        </section>
      </aside>

      <section className="min-w-0">
        {mode === "form" ? (
          <TicketForm onCreated={onCreated} onViewTicket={openTicket} />
        ) : mode === "detail" && selectedId ? (
          <TicketThread ticketId={selectedId} onLoaded={onThreadLoaded} />
        ) : (
          <div
            data-testid="tickets-empty"
            className="rounded-2xl border border-dashed border-black/10 bg-white/70 p-8 text-center"
          >
            <p className="text-sm text-flow-mute">{t("tickets.listEmpty")}</p>
            <div className="mt-4 flex justify-center">
              <Button onClick={startNew} testId="tickets-empty-new">
                <Plus className="h-4 w-4" />
                {t("tickets.newTicket")}
              </Button>
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
