import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Avatar, AVATAR_REFRESH_MS } from "./Avatar";

describe("Avatar automatic refresh", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("changes the URL every five minutes without a manual refresh button", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-22T00:00:00Z"));
    render(<Avatar uin={100001} version={7} />);
    const img = screen.getByRole("img") as HTMLImageElement;
    const before = img.getAttribute("src");
    expect(before).toContain("/api/qq/avatar/100001?");
    expect(before).toContain("v=7-");
    act(() => {
      vi.advanceTimersByTime(AVATAR_REFRESH_MS);
    });
    const after = img.getAttribute("src");
    expect(after).not.toBe(before);
  });
});
