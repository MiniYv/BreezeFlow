import { useEffect, useState } from "react";
import { ApiError } from "@/api/client";

// Session loss must bounce to the login screen at once, no manual reload.
export function redirectToLogin(): void {
  window.location.assign("/login");
}

// Polls one async source while the tab is visible, pausing when hidden.
export function usePolling<T>(
  load: () => Promise<T>,
  intervalMs: number,
): { data: T | null; error: string | null; loading: boolean; reload: () => void } {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    let alive = true;
    let timer: number | undefined;

    const run = async () => {
      try {
        const next = await load();
        if (!alive) return;
        setData(next);
        setError(null);
      } catch (err) {
        if (!alive) return;
        // An expired session stops the loop and bounces to login: polling a dead
        // session would only fill the console with 401s forever.
        if (err instanceof ApiError && err.status === 401) {
          redirectToLogin();
          return;
        }
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (alive) setLoading(false);
      }
    };

    const schedule = () => {
      timer = window.setTimeout(async () => {
        if (document.visibilityState === "visible") await run();
        schedule();
      }, intervalMs);
    };

    void run();
    schedule();

    return () => {
      alive = false;
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [load, intervalMs, tick]);

  return { data, error, loading, reload: () => setTick((n) => n + 1) };
}
