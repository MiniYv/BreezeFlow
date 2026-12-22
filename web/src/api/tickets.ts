import type { Ticket, TicketSubmitInput, TicketSubmitReply } from "./communityTypes";
import { PortalError, portalRequest } from "./portal";

// Ticket failure text is fixed English regardless of the panel locale.
export function generateTicketId(): string {
  const bytes = new Uint8Array(16);
  if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
    crypto.getRandomValues(bytes);
  } else {
    // jsdom/older runtimes without Web Crypto: still produce 32 lowercase hex.
    for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256);
  }
  return Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("");
}

export const TICKET_FAILURE_BASE = "Ticket submission failed.";

export function ticketFailureMessage(err: unknown): string {
  if (err instanceof PortalError) {
    if (err.status === 0) return `${TICKET_FAILURE_BASE} Please check your network connection.`;
    if (err.status === 413) return `${TICKET_FAILURE_BASE} Attachment is too large.`;
    if (err.status === 429) return `${TICKET_FAILURE_BASE} Too many requests. Please try again later.`;
    if (err.status === 400) {
      if (/too long/i.test(err.message)) return `${TICKET_FAILURE_BASE} Ticket content is too long.`;
      return `${TICKET_FAILURE_BASE} ${err.message}`;
    }
    if (err.status >= 500) return `${TICKET_FAILURE_BASE} Server returned an error. Please retry later.`;
    if (err.message) return `${TICKET_FAILURE_BASE} ${err.message}`;
  }
  if (err instanceof TypeError) return `${TICKET_FAILURE_BASE} Please check your network connection.`;
  return `${TICKET_FAILURE_BASE} Please try again.`;
}

export async function getTicket(id: string): Promise<Ticket> {
  const res = await portalRequest<{ ticket?: Ticket } & Partial<Ticket>>(
    "GET",
    `/api/tickets/${encodeURIComponent(id)}`,
  );
  return (res.ticket ?? res) as Ticket;
}

export const ticketsApi = {
  submit: (input: TicketSubmitInput) => portalRequest<TicketSubmitReply>("POST", "/api/tickets", input),
  get: getTicket,
};
