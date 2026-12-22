import { useEffect, useSyncExternalStore } from "react";
import { api, ApiError } from "@/api/client";
import { redirectToLogin } from "@/hooks/usePolling";
import type { InstanceView } from "@/api/types";

// One shared, permission-free directory for all local-panel account names and
// avatar versions. Every surface reads this same snapshot, so a nickname change
// updates all buttons/cards/tabs together on the next async poll.
type Snapshot = {
  instances: InstanceView[];
  loading: boolean;
  error: string | null;
};

const POLL_MS = 2000;
const NICK_CACHE_KEY = "bf.instance-nicknames";
let lastNames: Record<string, string> = {};
try {
  const raw = typeof window !== "undefined" ? window.localStorage.getItem(NICK_CACHE_KEY) : null;
  if (raw) lastNames = JSON.parse(raw) as Record<string, string>;
} catch {
  lastNames = {};
}
let snapshot: Snapshot = { instances: [], loading: true, error: null };
const listeners = new Set<() => void>();
let timer: number | undefined;
let inflight: Promise<void> | null = null;

function emit(next: Snapshot): void {
  snapshot = next;
  listeners.forEach((listener) => listener());
}

async function fetchInstances(): Promise<void> {
  if (inflight) return inflight;
  inflight = (async () => {
    try {
      const res = await api.instances();
      const instances = res.instances ?? [];
      // Remember the last live nickname per instance for instant paint on the
      // next launch; never replace it with the QQ number.
      let changed = false;
      for (const inst of instances) {
        const nick = (inst.nickname ?? "").trim();
        if (nick && lastNames[inst.id] !== nick) {
          lastNames[inst.id] = nick;
          changed = true;
        }
      }
      if (changed) {
        try {
          window.localStorage.setItem(NICK_CACHE_KEY, JSON.stringify(lastNames));
        } catch {
          // storage is optional; the next live poll still refreshes names
        }
      }
      emit({ instances, loading: false, error: null });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        redirectToLogin();
        return;
      }
      emit({
        instances: snapshot.instances,
        loading: false,
        error: err instanceof Error ? err.message : String(err),
      });
    } finally {
      inflight = null;
    }
  })();
  return inflight;
}

function startPolling(): void {
  if (timer !== undefined) return;
  void fetchInstances();
  timer = window.setInterval(() => {
    if (document.visibilityState === "visible") void fetchInstances();
  }, POLL_MS);
}

function stopPolling(): void {
  if (timer !== undefined) {
    window.clearInterval(timer);
    timer = undefined;
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  if (listeners.size === 1) startPolling();
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) stopPolling();
  };
}

function getSnapshot(): Snapshot {
  return snapshot;
}

export function useInstanceDirectory(): Snapshot & { refresh: () => Promise<void> } {
  useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  useEffect(() => {
    // Ensure the shared poller is running even if this hook mounted after a
    // listener was attached through another component.
    startPolling();
  }, []);
  return { ...snapshot, refresh: fetchInstances };
}

// Single display-name rule for every QQ account button/card/tab/select.
export function instanceDisplayName(
  inst?: Pick<InstanceView, "nickname" | "uin" | "id"> | null,
): string {
  if (!inst) return "";
  const nick = (inst.nickname ?? "").trim();
  if (nick) return nick;
  return lastNames[inst.id] || (inst.uin ? String(inst.uin) : "");
}
