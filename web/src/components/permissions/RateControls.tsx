import { useLocale } from "@/i18n";
import type { RateLimit } from "@/api/types";
import {
  RATE_WINDOWS,
  clampRate,
  rateRange,
  switchRateWindow,
  type RateWindow,
} from "@/lib/permissions";

// Slider plus unit select shared by group, action and server override controls.
export function RateControls({
  limit,
  disabled,
  testPrefix,
  onChange,
}: {
  limit: RateLimit;
  disabled: boolean;
  testPrefix: string;
  onChange: (next: RateLimit) => void;
}) {
  const { t, messages } = useLocale();
  const value = clampRate(limit);
  const range = rateRange(value.window);
  const window = value.window as RateWindow;
  return (
    <div className={`flex min-w-[200px] flex-1 items-center gap-2 ${disabled ? "opacity-50" : ""}`}>
      <input
        type="range"
        aria-label={`${t("permissions.editor.columns.limit")} ${testPrefix}`}
        data-testid={`${testPrefix}-slider`}
        min={range.min}
        max={range.max}
        step={range.step}
        value={value.count}
        disabled={disabled}
        onChange={(event) => onChange(clampRate({ ...value, count: Number(event.target.value) }))}
        className="h-2 flex-1 accent-flow-teal disabled:cursor-not-allowed"
      />
      <select
        aria-label={`${t("permissions.editor.columns.limit")} ${testPrefix} unit`}
        data-testid={`${testPrefix}-unit`}
        value={window}
        disabled={disabled}
        onChange={(event) => onChange(switchRateWindow(value, event.target.value as RateWindow))}
        className="rounded-lg border border-black/10 bg-white px-2 py-1 text-xs outline-none focus:border-flow-teal disabled:cursor-not-allowed"
      >
        {RATE_WINDOWS.map((item) => (
          <option key={item} value={item}>
            {item === "1m"
              ? messages.permissions.rate.unitMinute
              : item === "1h"
                ? messages.permissions.rate.unitHour
                : messages.permissions.rate.unitDay}
          </option>
        ))}
      </select>
    </div>
  );
}
