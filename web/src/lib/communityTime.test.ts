import { describe, expect, it } from "vitest";
import { formatBeijingTime, shortId, toDate, toIsoUtc } from "./communityTime";

describe("communityTime", () => {
  it("formats UTC instants in Asia/Shanghai with full seconds", () => {
    expect(formatBeijingTime("2026-12-21T16:30:05Z")).toBe("2026-12-22 00:30:05");
    expect(formatBeijingTime(Date.UTC(2026, 11, 21, 16, 30, 5) / 1000)).toBe("2026-12-22 00:30:05");
    expect(formatBeijingTime(Date.UTC(2026, 11, 21, 16, 30, 5))).toBe("2026-12-22 00:30:05");
  });

  it("handles the day boundary in Beijing time", () => {
    expect(formatBeijingTime("2026-12-21T15:59:59Z")).toBe("2026-12-21 23:59:59");
    expect(formatBeijingTime("2026-12-21T16:00:00Z")).toBe("2026-12-22 00:00:00");
  });

  it("returns an empty string for invalid or missing values", () => {
    expect(formatBeijingTime(null)).toBe("");
    expect(formatBeijingTime(undefined)).toBe("");
    expect(formatBeijingTime("not-a-date")).toBe("");
    expect(formatBeijingTime(Number.NaN)).toBe("");
    expect(toDate("")).toBeNull();
  });

  it("converts values to ISO UTC and shortens ids", () => {
    expect(toIsoUtc("2026-12-21T16:30:05Z")).toBe("2026-12-21T16:30:05.000Z");
    expect(shortId("0123456789abcdef0123456789abcdef")).toBe("01234567");
    expect(shortId("abc")).toBe("abc");
  });
});
