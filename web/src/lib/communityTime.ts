import type { TimeValue } from "@/api/communityTypes";

// Contract times are UTC unix seconds (some servers emit RFC3339). Everything
// shown to users is full Beijing time, never relative or truncated.

const BEIJING_TZ = "Asia/Shanghai";

const BEIJING_FORMAT = new Intl.DateTimeFormat("en-GB", {
  timeZone: BEIJING_TZ,
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

export function toDate(value: TimeValue | null | undefined): Date | null {
  if (value === null || value === undefined || value === "") return null;
  if (typeof value === "number") {
    if (!Number.isFinite(value)) return null;
    // Accept milliseconds as well although the contract uses seconds.
    const ms = Math.abs(value) > 1e12 ? value : value * 1000;
    const date = new Date(ms);
    return Number.isNaN(date.getTime()) ? null : date;
  }
  const raw = String(value).trim();
  if (/^\d+(\.\d+)?$/.test(raw)) {
    const numeric = Number(raw);
    const ms = Math.abs(numeric) > 1e12 ? numeric : numeric * 1000;
    const date = new Date(ms);
    return Number.isNaN(date.getTime()) ? null : date;
  }
  const date = new Date(raw);
  return Number.isNaN(date.getTime()) ? null : date;
}

export function formatBeijingTime(value: TimeValue | null | undefined): string {
  const date = toDate(value);
  if (!date) return "";
  const parts = BEIJING_FORMAT.formatToParts(date);
  const pick = (type: Intl.DateTimeFormatPartTypes): string => parts.find((part) => part.type === type)?.value ?? "";
  let hour = pick("hour");
  if (hour === "24") hour = "00";
  return `${pick("year")}-${pick("month")}-${pick("day")} ${hour}:${pick("minute")}:${pick("second")}`;
}

// ISO UTC is used inside diagnostics/log payloads; rendering stays Beijing time.
export function toIsoUtc(value: TimeValue | null | undefined): string {
  const date = toDate(value);
  return date ? date.toISOString() : "";
}

export function shortId(id: string): string {
  return (id || "").slice(0, 8);
}
