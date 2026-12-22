import { useCallback, useEffect, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import { Badge } from "@/components/ui/Badge";
import { Button } from "@/components/ui/Button";
import { useLocale } from "@/i18n";
import { formatBeijingTime } from "@/lib/communityTime";
import { ticketsApi } from "@/api/tickets";
import type { Ticket } from "@/api/communityTypes";

type Props = {
  ticketId: string;
  onLoaded?: (ticket: Ticket) => void;
};

const KNOWN_STATUS = new Set(["open", "replied", "closed"]);

function statusTone(status: string): "ok" | "warn" | "mute" {
  if (status === "replied") return "ok";
  if (status === "closed") return "mute";
  return "warn";
}

function diagnosticsText(diagnostics: unknown): string {
  if (diagnostics === undefined || diagnostics === null) return "";
  if (typeof diagnostics === "string") return diagnostics;
  try {
    return JSON.stringify(diagnostics, null, 2);
  } catch {
    return String(diagnostics);
  }
}

export function TicketThread({ ticketId, onLoaded }: Props) {
  const { t } = useLocale();
  const [ticket, setTicket] = useState<Ticket | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [tick, setTick] = useState(0);
  const onLoadedRef = useRef(onLoaded);
  onLoadedRef.current = onLoaded;

  useEffect(() => {
    let alive = true;
    setLoading(true);
    setError("");
    ticketsApi
      .get(ticketId)
      .then((next) => {
        if (!alive) return;
        setTicket(next);
        onLoadedRef.current?.(next);
      })
      .catch((err: unknown) => {
        if (!alive) return;
        setError(err instanceof Error && err.message ? err.message : t("tickets.thread.loadFailed"));
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [ticketId, tick, t]);

  const reload = useCallback(() => setTick((n) => n + 1), []);

  if (loading && !ticket) {
    return <p className="text-sm text-flow-mute">{t("tickets.thread.loading")}</p>;
  }
  if (error && !ticket) {
    return (
      <div data-testid="ticket-thread-error" className="rounded-2xl border border-black/5 bg-white/90 p-5 text-sm text-red-700">
        {error}
      </div>
    );
  }
  if (!ticket) return null;

  const statusKey = KNOWN_STATUS.has(ticket.status) ? ticket.status : "open";
  const statusText = KNOWN_STATUS.has(ticket.status) ? t(`tickets.status.${statusKey}`) : ticket.status;
  const diagnostics = diagnosticsText(ticket.diagnostics);
  const replies = ticket.replies ?? [];

  return (
    <section data-testid="ticket-thread" className="rounded-2xl border border-black/5 bg-white/90 p-5 shadow-sm">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 data-testid="ticket-thread-title" className="break-words text-base font-semibold text-flow-ink">
            {ticket.title}
          </h3>
          <div className="mt-1 flex flex-wrap items-center gap-2 text-[11px] text-flow-mute">
            <Badge tone={statusTone(ticket.status)}>
              <span data-testid="ticket-thread-status">{statusText}</span>
            </Badge>
            <span>{t(`tickets.categories.${ticket.category}`)}</span>
            <span className="font-mono">{ticket.id}</span>
          </div>
        </div>
        <Button variant="ghost" size="sm" onClick={reload} testId="ticket-thread-refresh">
          <RefreshCw className="h-3.5 w-3.5" />
          {t("tickets.thread.refresh")}
        </Button>
      </div>

      <dl className="mt-3 grid gap-1 text-[11px] text-flow-mute sm:grid-cols-2">
        <div>
          <dt className="inline">{t("tickets.thread.created")}: </dt>
          <dd className="inline font-mono">{formatBeijingTime(ticket.created_at)}</dd>
        </div>
        {ticket.updated_at ? (
          <div>
            <dt className="inline">{t("tickets.thread.updated")}: </dt>
            <dd className="inline font-mono">{formatBeijingTime(ticket.updated_at)}</dd>
          </div>
        ) : null}
      </dl>

      <div className="mt-4 rounded-xl bg-black/[0.03] p-3">
        <p className="mb-1 text-[11px] font-medium text-flow-mute">{t("tickets.thread.content")}</p>
        <p className="whitespace-pre-wrap break-words text-sm text-flow-ink">{ticket.content}</p>
      </div>

      {diagnostics ? (
        <details className="mt-3 rounded-xl bg-black/[0.03] p-3" data-testid="ticket-thread-diagnostics">
          <summary className="cursor-pointer text-xs font-medium text-flow-ink">
            {t("tickets.thread.diagnostics")}
          </summary>
          <pre className="mt-2 max-h-56 overflow-auto whitespace-pre-wrap break-all font-mono text-[11px] text-flow-ink/80">
            {diagnostics}
          </pre>
        </details>
      ) : null}

      <div className="mt-5">
        <h4 className="text-sm font-semibold text-flow-ink">{t("tickets.thread.replies")}</h4>
        {replies.length === 0 ? (
          <p data-testid="ticket-no-replies" className="mt-2 text-xs text-flow-mute">
            {t("tickets.thread.noReplies")}
          </p>
        ) : (
          <ol className="mt-3 space-y-3" data-testid="ticket-replies">
            {replies.map((reply) => (
              <li key={reply.id} data-testid={`ticket-reply-${reply.id}`} className="rounded-xl border border-black/5 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                  <span className="font-medium text-flow-ink">
                    {reply.author === "admin" ? t("tickets.thread.admin") : reply.author}
                    {reply.bfid ? <span className="ml-1 font-mono text-flow-mute">#{reply.bfid}</span> : null}
                  </span>
                  <span className="font-mono text-flow-mute">{formatBeijingTime(reply.created_at)}</span>
                </div>
                <p className="mt-2 whitespace-pre-wrap break-words text-sm text-flow-ink">{reply.content}</p>
              </li>
            ))}
          </ol>
        )}
      </div>

      {error ? (
        <p role="alert" className="mt-3 text-xs text-red-700">
          {error}
        </p>
      ) : null}
    </section>
  );
}
