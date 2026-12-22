import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "@/i18n";
import { ToastProvider } from "@/components/ui/Toast";
import { PortalError } from "@/api/portal";
import { ticketFailureMessage } from "@/api/tickets";
import { clearTicketIndex, readTicketIndex, upsertTicketIndex } from "@/lib/communityCache";
import type { Ticket, TicketSubmitInput, TicketSubmitReply } from "@/api/communityTypes";
import { TicketsPanel } from "./TicketsPanel";

const ticketMocks = vi.hoisted(() => ({ submit: vi.fn(), get: vi.fn() }));
const clientMocks = vi.hoisted(() => ({ state: vi.fn(), system: vi.fn(), logs: vi.fn() }));

vi.mock("@/api/tickets", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/tickets")>();
  return { ...actual, ticketsApi: ticketMocks };
});

vi.mock("@/api/client", () => ({
  api: { state: clientMocks.state, system: clientMocks.system, logs: clientMocks.logs },
}));

const WARN_LOG = {
  id: 10,
  time: Date.UTC(2026, 11, 21, 16, 30, 5) / 1000,
  level: "warn",
  scope: "proxy",
  msg: "compat warning",
};
const ERROR_LOG = {
  id: 11,
  time: Date.UTC(2026, 11, 21, 16, 31, 5) / 1000,
  level: "error",
  scope: "ui",
  msg: "request failed",
};

function renderPanel() {
  return render(
    <LocaleProvider>
      <ToastProvider>
        <MemoryRouter>
          <TicketsPanel />
        </MemoryRouter>
      </ToastProvider>
    </LocaleProvider>,
  );
}

function submitReplyFor(input: TicketSubmitInput): TicketSubmitReply {
  return { id: input.id, created: true, duplicate: false, status: "open", created_at: 1766334605 };
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  clearTicketIndex();
  localStorage.setItem("bf.locale", "zh-CN");
  window.confirm = vi.fn(() => true);
  clientMocks.state.mockResolvedValue({ version: "1.2.3", instances: [{ id: "inst-1" }] });
  clientMocks.system.mockResolvedValue({ os: "Windows" });
  clientMocks.logs.mockImplementation((_id: string, level: string) =>
    Promise.resolve({ logs: level === "warn" ? [WARN_LOG] : [ERROR_LOG] }),
  );
  ticketMocks.submit.mockImplementation((input: TicketSubmitInput) => Promise.resolve(submitReplyFor(input)));
});

describe("ticketFailureMessage", () => {
  it("maps failures to fixed English messages", () => {
    expect(ticketFailureMessage(new PortalError(0, "offline"))).toContain("Please check your network connection.");
    expect(ticketFailureMessage(new PortalError(413, "big"))).toContain("Attachment is too large.");
    expect(ticketFailureMessage(new PortalError(400, "content too long"))).toContain("Ticket content is too long.");
    expect(ticketFailureMessage(new PortalError(502, "bad gateway"))).toContain("Server returned an error");
    expect(ticketFailureMessage(new PortalError(429, "slow"))).toContain("Too many requests");
    expect(ticketFailureMessage(new Error("anything"))).toBe("Ticket submission failed. Please try again.");
  });
});

describe("TicketsPanel form", () => {
  it("validates required fields, keeps contact optional and shows a copyable ticket id", async () => {
    renderPanel();
    fireEvent.click(screen.getByTestId("tickets-new"));
    fireEvent.click(screen.getByTestId("ticket-submit"));
    expect(await screen.findByTestId("ticket-form-error")).toHaveTextContent("Title is required.");
    expect(ticketMocks.submit).not.toHaveBeenCalled();

    fireEvent.change(screen.getByTestId("ticket-title"), { target: { value: "Login broken" } });
    fireEvent.change(screen.getByTestId("ticket-content"), { target: { value: "Steps to reproduce" } });
    fireEvent.click(screen.getByTestId("ticket-submit"));
    await waitFor(() => expect(ticketMocks.submit).toHaveBeenCalledTimes(1));

    const payload = ticketMocks.submit.mock.calls[0][0] as TicketSubmitInput;
    expect(payload.id).toMatch(/^[0-9a-f]{32}$/);
    expect(payload.category).toBe("bug");
    expect(payload.title).toBe("Login broken");
    expect(payload.content).toBe("Steps to reproduce");
    expect("contact" in payload).toBe(false);
    expect("diagnostics" in payload).toBe(false);
    expect(payload.app_version).toBe("1.2.3");
    expect(payload.os).toBe("Windows");

    await screen.findByTestId("ticket-success");
    expect(screen.getByTestId("ticket-success-id")).toHaveTextContent(payload.id);
    expect(screen.getByTestId(`ticket-list-item-${payload.id}`)).toBeInTheDocument();
    expect(readTicketIndex().some((entry) => entry.id === payload.id && entry.title === "Login broken")).toBe(true);

    fireEvent.click(screen.getByTestId("ticket-copy"));
    await waitFor(() => expect(screen.getByTestId("ticket-copy")).toHaveTextContent("已复制"));
  });

  it("submits optional contact and the chosen category when provided", async () => {
    renderPanel();
    fireEvent.click(screen.getByTestId("tickets-new"));
    fireEvent.change(screen.getByTestId("ticket-category"), { target: { value: "suggestion" } });
    fireEvent.change(screen.getByTestId("ticket-title"), { target: { value: "Idea" } });
    fireEvent.change(screen.getByTestId("ticket-content"), { target: { value: "Please add this" } });
    fireEvent.change(screen.getByTestId("ticket-contact"), { target: { value: "mail@example.invalid" } });
    fireEvent.click(screen.getByTestId("ticket-submit"));
    await waitFor(() => expect(ticketMocks.submit).toHaveBeenCalledTimes(1));
    const payload = ticketMocks.submit.mock.calls[0][0] as TicketSubmitInput;
    expect(payload.category).toBe("suggestion");
    expect(payload.contact).toBe("mail@example.invalid");
  });

  it("defaults diagnostics to off, previews WARN and ERROR summaries and attaches them when checked", async () => {
    renderPanel();
    fireEvent.click(screen.getByTestId("tickets-new"));
    const checkbox = screen.getByTestId("ticket-diagnostics") as HTMLInputElement;
    expect(checkbox.checked).toBe(false);
    expect(screen.queryByTestId("ticket-preview")).toBeNull();

    fireEvent.click(checkbox);
    fireEvent.click(screen.getByTestId("ticket-preview"));
    const preview = await screen.findByTestId("ticket-diagnostics-preview");
    expect(preview.textContent).toContain("WARN");
    expect(preview.textContent).toContain("ERROR");
    expect(preview.textContent).toContain("compat warning");
    expect(preview.textContent).toContain("request failed");
    expect(preview.textContent).toContain("app_version: 1.2.3");
    expect(clientMocks.logs).toHaveBeenCalledWith("all", "warn", 100);
    expect(clientMocks.logs).toHaveBeenCalledWith("all", "error", 100);

    fireEvent.change(screen.getByTestId("ticket-title"), { target: { value: "Diagnostic ticket" } });
    fireEvent.change(screen.getByTestId("ticket-content"), { target: { value: "With logs" } });
    fireEvent.click(screen.getByTestId("ticket-submit"));
    await waitFor(() => expect(ticketMocks.submit).toHaveBeenCalledTimes(1));
    const payload = ticketMocks.submit.mock.calls[0][0] as TicketSubmitInput;
    const diagnostics = payload.diagnostics as { logs: { level: string }[] };
    expect(diagnostics.logs.map((entry) => entry.level)).toEqual(expect.arrayContaining(["warn", "error"]));
  });

  it("shows an English red toast, keeps the form and reuses the same id on retry", async () => {
    ticketMocks.submit
      .mockRejectedValueOnce(new PortalError(500, "boom"))
      .mockImplementationOnce((input: TicketSubmitInput) => Promise.resolve(submitReplyFor(input)));
    renderPanel();
    fireEvent.click(screen.getByTestId("tickets-new"));
    fireEvent.change(screen.getByTestId("ticket-title"), { target: { value: "Broken" } });
    fireEvent.change(screen.getByTestId("ticket-content"), { target: { value: "Details" } });
    fireEvent.click(screen.getByTestId("ticket-submit"));

    const toast = await screen.findByTestId("ticket-submit-error");
    expect(toast.textContent).toContain("Ticket submission failed.");
    expect(toast.textContent).toContain("Server returned an error");
    expect(toast.className).toContain("bg-red");
    expect(toast.className).toContain("rounded-xl");
    expect((screen.getByTestId("ticket-title") as HTMLInputElement).value).toBe("Broken");
    expect((screen.getByTestId("ticket-content") as HTMLTextAreaElement).value).toBe("Details");
    expect(screen.queryByTestId("ticket-success")).toBeNull();

    const firstId = (ticketMocks.submit.mock.calls[0][0] as TicketSubmitInput).id;
    fireEvent.click(screen.getByTestId("ticket-submit"));
    await waitFor(() => expect(ticketMocks.submit).toHaveBeenCalledTimes(2));
    const secondId = (ticketMocks.submit.mock.calls[1][0] as TicketSubmitInput).id;
    expect(secondId).toBe(firstId);
    await screen.findByTestId("ticket-success");
  });
});

describe("TicketsPanel list and thread", () => {
  const TICKET_ID = "a".repeat(32);

  const TICKET: Ticket = {
    id: TICKET_ID,
    category: "bug",
    title: "Existing ticket",
    content: "Original details",
    status: "replied",
    created_at: "2026-12-21T16:30:05Z",
    updated_at: "2026-12-21T17:00:00Z",
    diagnostics: { logs: [{ level: "warn", msg: "compat warning" }] },
    replies: [
      {
        id: "rep-1",
        author: "admin",
        bfid: 10000,
        content: "We fixed it",
        created_at: "2026-12-21T17:00:00Z",
      },
    ],
  };

  it("shows ticket details and the admin reply timeline", async () => {
    upsertTicketIndex({
      id: TICKET_ID,
      title: "Existing ticket",
      category: "bug",
      status: "replied",
      createdAt: 1766334605000,
      updatedAt: 1766334200000,
    });
    ticketMocks.get.mockResolvedValue(TICKET);
    renderPanel();
    fireEvent.click(await screen.findByTestId(`ticket-list-item-${TICKET_ID}`));
    const thread = await screen.findByTestId("ticket-thread");
    expect(thread).toHaveTextContent("Existing ticket");
    expect(screen.getByTestId("ticket-thread-status")).toHaveTextContent("已回复");
    expect(thread).toHaveTextContent("Original details");
    expect(thread).toHaveTextContent("We fixed it");
    expect(thread).toHaveTextContent("系统管理员");
    expect(screen.getByTestId("ticket-reply-rep-1")).toHaveTextContent("2026-12-22 01:00:00");
    expect(screen.getByTestId("ticket-thread-diagnostics")).toBeInTheDocument();
    expect(ticketMocks.get).toHaveBeenCalledWith(TICKET_ID);

    const before = ticketMocks.get.mock.calls.length;
    fireEvent.click(screen.getByTestId("ticket-thread-refresh"));
    await waitFor(() => expect(ticketMocks.get.mock.calls.length).toBeGreaterThan(before));
  });

  it("queries a ticket by id, reports failures and filters the local index", async () => {
    const OPEN_ID = "b".repeat(32);
    upsertTicketIndex({
      id: OPEN_ID,
      title: "Open ticket",
      category: "bug",
      status: "open",
      createdAt: 1766334605000,
      updatedAt: 1766334605000,
    });
    ticketMocks.get.mockResolvedValueOnce(TICKET);
    renderPanel();

    const filter = screen.getByTestId("tickets-filter") as HTMLSelectElement;
    fireEvent.change(filter, { target: { value: "replied" } });
    expect(screen.queryByTestId(`ticket-list-item-${OPEN_ID}`)).toBeNull();
    fireEvent.change(filter, { target: { value: "all" } });
    expect(screen.getByTestId(`ticket-list-item-${OPEN_ID}`)).toBeInTheDocument();

    fireEvent.change(screen.getByTestId("ticket-lookup-input"), { target: { value: TICKET_ID } });
    fireEvent.click(screen.getByTestId("ticket-lookup-submit"));
    await waitFor(() => expect(ticketMocks.get).toHaveBeenCalledWith(TICKET_ID));
    await screen.findByTestId("ticket-thread");
    expect(readTicketIndex().some((entry) => entry.id === TICKET_ID && entry.status === "replied")).toBe(true);

    ticketMocks.get.mockRejectedValueOnce(new Error("The requested item was not found."));
    fireEvent.change(screen.getByTestId("ticket-lookup-input"), { target: { value: "c".repeat(32) } });
    fireEvent.click(screen.getByTestId("ticket-lookup-submit"));
    expect(await screen.findByTestId("ticket-lookup-error")).toHaveTextContent(
      "The requested item was not found.",
    );
  });
});
