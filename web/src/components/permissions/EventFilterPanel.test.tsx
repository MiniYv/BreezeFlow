import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "@/i18n";
import { ToastProvider } from "@/components/ui/Toast";
import { EventFilterPanel } from "./EventFilterPanel";
import type { EventFilterState } from "@/api/types";

const mocks = vi.hoisted(() => ({
  eventFilter: vi.fn(),
  setEventFilter: vi.fn(),
  addEventFilterEntries: vi.fn(),
  renameEventFilterEntry: vi.fn(),
  deleteEventFilterEntry: vi.fn(),
  refreshEventFilter: vi.fn(),
  instances: vi.fn(),
}));

vi.mock("@/api/client", () => ({
  api: mocks,
  setCsrfToken: vi.fn(),
  ApiError: class ApiError extends Error {
    status: number;
    constructor(message: string, status: number) {
      super(message);
      this.status = status;
    }
  },
}));

// The account scope selector reads the shared instance list.
mocks.instances.mockResolvedValue({ instances: [] });

function state(overrides: Partial<EventFilterState> = {}): EventFilterState {
  return {
    enabled: false,
    mode: "blacklist",
    entries: [
      { kind: "private", uin: 100001, name: "好友甲", nameSource: "api" },
      { kind: "group", uin: 200002, name: "测试群", nameSource: "manual" },
    ],
    ...overrides,
  };
}

function renderPanel() {
  return render(
    <LocaleProvider>
      <ToastProvider>
        <EventFilterPanel />
      </ToastProvider>
    </LocaleProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.setItem("bf.locale", "zh-CN");
  window.confirm = vi.fn(() => true);
  mocks.eventFilter.mockResolvedValue(state());
  mocks.setEventFilter.mockImplementation((patch: Partial<EventFilterState>) =>
    Promise.resolve(state(patch)),
  );
  mocks.addEventFilterEntries.mockResolvedValue({
    added: [123456],
    skipped: [],
    invalid: [],
    filter: state({ entries: [...state().entries, { kind: "private", uin: 123456, name: "" }] }),
  });
  mocks.renameEventFilterEntry.mockResolvedValue(state({ entries: state().entries }));
  mocks.deleteEventFilterEntry.mockResolvedValue(state({ entries: [state().entries[0]] }));
  mocks.refreshEventFilter.mockResolvedValue({ refreshed: 1, failed: 0, filter: state() });
});

describe("EventFilterPanel", () => {
  it("lists entries with kind, uin, name and avatar source", async () => {
    renderPanel();
    const entry = await screen.findByTestId("event-filter-entry-private-100001");
    expect(entry.textContent).toContain("100001");
    expect(entry.textContent).toContain("好友甲");
    expect(entry.textContent).toContain("私聊");
    const img = entry.querySelector("img") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe("/api/qq/avatar/100001?kind=private");
    const group = screen.getByTestId("event-filter-entry-group-200002");
    const groupImg = group.querySelector("img") as HTMLImageElement;
    expect(groupImg.getAttribute("src")).toBe("/api/qq/avatar/200002?kind=group");
    expect(group.textContent).toContain("手动");
  });

  it("filters entries by kind", async () => {
    renderPanel();
    await screen.findByTestId("event-filter-entry-private-100001");
    fireEvent.change(screen.getByTestId("event-filter-kind-filter"), {
      target: { value: "group" },
    });
    expect(screen.queryByTestId("event-filter-entry-private-100001")).toBeNull();
    expect(screen.getByTestId("event-filter-entry-group-200002")).toBeTruthy();
  });

  it("toggles the master switch immediately", async () => {
    renderPanel();
    const toggle = await screen.findByTestId("event-filter-enabled");
    fireEvent.click(toggle);
    await waitFor(() => expect(mocks.setEventFilter).toHaveBeenCalledWith({ enabled: true }));
  });

  it("switches to whitelist and asks before enabling an empty whitelist", async () => {
    mocks.eventFilter.mockResolvedValue(state({ entries: [] }));
    renderPanel();
    await screen.findByTestId("event-filter-enabled");
    window.confirm = vi.fn(() => false);
    fireEvent.click(screen.getByTestId("event-filter-mode-whitelist"));
    expect(window.confirm).toHaveBeenCalled();
    expect(mocks.setEventFilter).not.toHaveBeenCalled();
    window.confirm = vi.fn(() => true);
    fireEvent.click(screen.getByTestId("event-filter-mode-whitelist"));
    await waitFor(() => expect(mocks.setEventFilter).toHaveBeenCalledWith({ mode: "whitelist" }));
  });

  it("adds multiple comma separated uins from a modal", async () => {
    renderPanel();
    await screen.findByTestId("event-filter-enabled");
    fireEvent.click(screen.getByTestId("event-filter-add"));
    expect(await screen.findByTestId("event-filter-add-modal")).toBeTruthy();
    fireEvent.change(screen.getByTestId("event-filter-add-kind"), {
      target: { value: "private" },
    });
    fireEvent.change(screen.getByTestId("event-filter-add-uins"), {
      target: { value: "123456, 123456, abc" },
    });
    fireEvent.click(screen.getByTestId("event-filter-add-submit"));
    await waitFor(() =>
      expect(mocks.addEventFilterEntries).toHaveBeenCalledWith("private", "123456, 123456, abc", 0),
    );
  });

  it("renames a manual entry through its own modal", async () => {
    renderPanel();
    await screen.findByTestId("event-filter-entry-group-200002");
    fireEvent.click(screen.getByTestId("event-filter-rename-group-200002"));
    const input = await screen.findByTestId("event-filter-rename-input");
    fireEvent.change(input, { target: { value: "新名字" } });
    fireEvent.click(screen.getByTestId("event-filter-rename-submit"));
    await waitFor(() =>
      expect(mocks.renameEventFilterEntry).toHaveBeenCalledWith("group", 200002, "新名字", 0),
    );
  });

  it("deletes an entry and refreshes profiles", async () => {
    renderPanel();
    await screen.findByTestId("event-filter-entry-private-100001");
    fireEvent.click(screen.getByTestId("event-filter-delete-private-100001"));
    await waitFor(() =>
      expect(mocks.deleteEventFilterEntry).toHaveBeenCalledWith("private", 100001, 0),
    );
    fireEvent.click(screen.getByTestId("event-filter-refresh"));
    await waitFor(() => expect(mocks.refreshEventFilter).toHaveBeenCalled());
  });
});
