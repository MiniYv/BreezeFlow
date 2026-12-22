import { render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "@/i18n";
import { NotificationBell, formatUnreadCount } from "./NotificationBell";
import { writeSession } from "@/lib/communityCache";
import { makeUser } from "@/test/communityFixtures";
import type { PortalConfig } from "@/api/communityTypes";

const mocks = vi.hoisted(() => ({
  config: vi.fn(),
  notifications: vi.fn(),
}));

vi.mock("@/api/community", () => ({ communityApi: mocks }));

const USER = makeUser({ userId: "u-me", bfid: 12345, nickname: "Me" });
const ENABLED: PortalConfig = {
  enabled: true,
  ticketsEnabled: true,
  communityEnabled: true,
  communityWsUrl: "/api/community/ws",
};

function renderBell() {
  return render(
    <LocaleProvider>
      <MemoryRouter initialEntries={["/"]}>
        <Routes>
          <Route path="/" element={<NotificationBell />} />
          <Route path="/community" element={<div data-testid="community-route" />} />
        </Routes>
      </MemoryRouter>
    </LocaleProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  localStorage.setItem("bf.locale", "zh-CN");
  mocks.config.mockResolvedValue(ENABLED);
  mocks.notifications.mockResolvedValue({ notifications: [], unreadCount: 0 });
});

describe("formatUnreadCount", () => {
  it("shows nothing for zero, digits up to 99 and 99+ above", () => {
    expect(formatUnreadCount(0)).toBe("");
    expect(formatUnreadCount(-3)).toBe("");
    expect(formatUnreadCount(1)).toBe("1");
    expect(formatUnreadCount(99)).toBe("99");
    expect(formatUnreadCount(100)).toBe("99+");
    expect(formatUnreadCount(12345)).toBe("99+");
  });
});

describe("NotificationBell", () => {
  it("stays hidden when the portal or community is disabled", async () => {
    writeSession({ token: "tok", user: USER });
    mocks.config.mockResolvedValue({ ...ENABLED, communityEnabled: false });
    renderBell();
    await waitFor(() => expect(mocks.config).toHaveBeenCalled());
    expect(screen.queryByTestId("community-notification-bell")).toBeNull();
    expect(mocks.notifications).not.toHaveBeenCalled();
  });

  it("stays hidden when the config request fails", async () => {
    writeSession({ token: "tok", user: USER });
    mocks.config.mockRejectedValue(new Error("not found"));
    renderBell();
    await waitFor(() => expect(mocks.config).toHaveBeenCalled());
    expect(screen.queryByTestId("community-notification-bell")).toBeNull();
  });

  it("stays hidden without a community session", async () => {
    renderBell();
    await waitFor(() => expect(mocks.config).toHaveBeenCalled());
    expect(screen.queryByTestId("community-notification-bell")).toBeNull();
    expect(mocks.notifications).not.toHaveBeenCalled();
  });

  it("shows the unread count and navigates to community messages on click", async () => {
    writeSession({ token: "tok", user: USER });
    mocks.notifications.mockResolvedValue({ notifications: [], unreadCount: 5 });
    renderBell();
    const bell = await screen.findByTestId("community-notification-bell");
    expect(await screen.findByTestId("community-unread-badge")).toHaveTextContent("5");
    bell.click();
    expect(await screen.findByTestId("community-route")).toBeInTheDocument();
  });

  it("caps the badge at 99+ and hides it when nothing is unread", async () => {
    writeSession({ token: "tok", user: USER });
    mocks.notifications.mockResolvedValue({ notifications: [], unreadCount: 120 });
    const first = renderBell();
    expect(await screen.findByTestId("community-unread-badge")).toHaveTextContent("99+");
    first.unmount();

    mocks.notifications.mockResolvedValue({ notifications: [], unreadCount: 0 });
    renderBell();
    await screen.findByTestId("community-notification-bell");
    await waitFor(() => expect(mocks.notifications).toHaveBeenCalledTimes(2));
    expect(screen.queryByTestId("community-unread-badge")).toBeNull();
  });

  it("degrades silently when loading notifications fails", async () => {
    writeSession({ token: "tok", user: USER });
    mocks.notifications.mockRejectedValue(new Error("network"));
    renderBell();
    expect(await screen.findByTestId("community-notification-bell")).toBeInTheDocument();
    expect(screen.queryByTestId("community-unread-badge")).toBeNull();
  });
});
