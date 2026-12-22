// WebSocket client for community events. Fully self-healing: exponential
// backoff with jitter, heartbeat ping/pong, resume by last seq, immediate
// reconnect on visibility/online, and a polling fallback when WS is unusable.

export type RealtimeStatus = "idle" | "connecting" | "connected" | "reconnecting" | "polling";

export type RealtimeEvent = {
  type: string;
  seq?: number;
  data?: unknown;
};

export type RealtimeOptions = {
  url: string;
  token: string;
  lastSeq?: number;
  WebSocketImpl?: typeof WebSocket | null;
  backoffBaseMs?: number;
  backoffMaxMs?: number;
  heartbeatMs?: number;
  pongTimeoutMs?: number;
  pollMs?: number;
  fallbackAfter?: number;
  random?: () => number;
  onEvent: (event: RealtimeEvent) => void;
  onStatus?: (status: RealtimeStatus) => void;
  onPoll?: () => void;
  onBinary?: (data: ArrayBuffer | Blob) => void;
};

export type RealtimeHandle = {
  stop: () => void;
  getStatus: () => RealtimeStatus;
  getLastSeq: () => number;
  reconnectNow: () => void;
};

export function backoffDelay(
  attempt: number,
  random: () => number = Math.random,
  baseMs = 1000,
  maxMs = 30000,
): number {
  const exponential = Math.min(maxMs, baseMs * 2 ** Math.max(0, attempt));
  const jitter = exponential * 0.2 * random();
  return Math.round(Math.min(maxMs, exponential + jitter));
}

export function buildSocketUrl(baseUrl: string, token: string): string {
  const separator = baseUrl.includes("?") ? "&" : "?";
  return `${baseUrl}${separator}token=${encodeURIComponent(token)}`;
}

// The portal config may return a same-origin relative path (the obrtd proxy
// route) or an absolute ws/wss URL. Relative paths use the panel's own scheme
// and host so the browser sends the panel session cookie automatically.
export function resolveSocketBase(
  raw: string,
  location: { protocol: string; host: string } | null = typeof window !== "undefined" ? window.location : null,
): string {
  const value = (raw || "").trim();
  if (!value) return "";
  if (/^wss?:\/\//i.test(value)) return value;
  if (value.startsWith("/") && location) {
    const scheme = location.protocol === "https:" ? "wss:" : "ws:";
    return `${scheme}//${location.host}${value}`;
  }
  return value;
}

export function createCommunityRealtime(options: RealtimeOptions): RealtimeHandle {
  const random = options.random ?? Math.random;
  const baseMs = options.backoffBaseMs ?? 1000;
  const maxMs = options.backoffMaxMs ?? 30000;
  const heartbeatMs = options.heartbeatMs ?? 25000;
  const pongTimeoutMs = options.pongTimeoutMs ?? 10000;
  const pollMs = options.pollMs ?? 8000;
  const fallbackAfter = options.fallbackAfter ?? 2;
  const WS: typeof WebSocket | null =
    options.WebSocketImpl !== undefined
      ? options.WebSocketImpl
      : typeof WebSocket !== "undefined"
        ? WebSocket
        : null;

  const url = buildSocketUrl(resolveSocketBase(options.url), options.token);
  let socket: WebSocket | null = null;
  let status: RealtimeStatus = "idle";
  let stopped = false;
  let attempt = 0;
  let failedAttempts = 0;
  let lastSeq = options.lastSeq ?? 0;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  let pongTimer: ReturnType<typeof setTimeout> | null = null;
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  const setStatus = (next: RealtimeStatus) => {
    if (status === next) return;
    status = next;
    options.onStatus?.(next);
  };

  const clearPong = () => {
    if (pongTimer !== null) {
      clearTimeout(pongTimer);
      pongTimer = null;
    }
  };

  const clearHeartbeat = () => {
    if (heartbeatTimer !== null) {
      clearInterval(heartbeatTimer);
      heartbeatTimer = null;
    }
    clearPong();
  };

  const stopPoll = () => {
    if (pollTimer !== null) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
  };

  const startPoll = () => {
    if (pollTimer !== null || stopped) return;
    pollTimer = setInterval(() => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
      options.onPoll?.();
    }, pollMs);
  };

  const send = (payload: unknown) => {
    try {
      if (socket && socket.readyState === 1) socket.send(JSON.stringify(payload));
    } catch {
      // A send failure is followed by a close event that drives reconnect.
    }
  };

  const scheduleReconnect = () => {
    if (stopped || reconnectTimer !== null) return;
    if (failedAttempts >= fallbackAfter) {
      setStatus("polling");
      startPoll();
    } else {
      setStatus("reconnecting");
    }
    const delay = backoffDelay(attempt, random, baseMs, maxMs);
    attempt += 1;
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      connect();
    }, delay);
  };

  const handleDrop = () => {
    if (stopped) return;
    const current = socket;
    if (!current) return;
    socket = null;
    clearHeartbeat();
    current.onopen = null;
    current.onmessage = null;
    current.onerror = null;
    current.onclose = null;
    try {
      current.close();
    } catch {
      // Ignore close errors on a dead socket.
    }
    failedAttempts += 1;
    scheduleReconnect();
  };

  const startHeartbeat = () => {
    clearHeartbeat();
    heartbeatTimer = setInterval(() => {
      send({ type: "ping" });
      clearPong();
      pongTimer = setTimeout(() => {
        // No traffic after a ping means the link is dead even if TCP is open.
        handleDrop();
      }, pongTimeoutMs);
    }, heartbeatMs);
  };

  const connect = () => {
    if (stopped) return;
    if (!WS) {
      failedAttempts = fallbackAfter;
      setStatus("polling");
      startPoll();
      return;
    }
    if (socket) return;
    setStatus(status === "idle" ? "connecting" : "reconnecting");
    let created: WebSocket;
    try {
      created = new WS(url);
    } catch {
      failedAttempts += 1;
      scheduleReconnect();
      return;
    }
    socket = created;

    created.onopen = () => {
      if (socket !== created) return;
      attempt = 0;
      failedAttempts = 0;
      stopPoll();
      setStatus("connected");
      if (lastSeq > 0) send({ type: "resume", lastSeq });
      startHeartbeat();
    };

    created.onmessage = (event: MessageEvent) => {
      if (socket !== created) return;
      clearPong();
      const raw: unknown = event.data;
      if (typeof raw !== "string") {
        options.onBinary?.(raw as ArrayBuffer | Blob);
        return;
      }
      let parsed: unknown;
      try {
        parsed = JSON.parse(raw);
      } catch {
        return;
      }
      if (!parsed || typeof parsed !== "object") return;
      const message = parsed as RealtimeEvent;
      if (typeof message.seq === "number" && message.seq > lastSeq) lastSeq = message.seq;
      if (message.type === "pong") return;
      if (typeof message.type === "string" && message.type) options.onEvent(message);
    };

    created.onerror = () => {
      // Browsers fire close after error; reconnection is handled on close.
    };

    created.onclose = () => {
      if (socket !== created) return;
      handleDrop();
    };
  };

  const reconnectNow = () => {
    if (stopped) return;
    if (socket && (socket.readyState === 0 || socket.readyState === 1)) return;
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    attempt = 0;
    failedAttempts = 0;
    connect();
  };

  const onVisibility = () => {
    if (typeof document !== "undefined" && document.visibilityState === "visible") reconnectNow();
  };
  const onOnline = () => reconnectNow();

  if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
    window.addEventListener("online", onOnline);
  }
  if (typeof document !== "undefined" && typeof document.addEventListener === "function") {
    document.addEventListener("visibilitychange", onVisibility);
  }

  connect();

  return {
    stop() {
      stopped = true;
      if (reconnectTimer !== null) {
        clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      clearHeartbeat();
      stopPoll();
      if (typeof window !== "undefined" && typeof window.removeEventListener === "function") {
        window.removeEventListener("online", onOnline);
      }
      if (typeof document !== "undefined" && typeof document.removeEventListener === "function") {
        document.removeEventListener("visibilitychange", onVisibility);
      }
      const current = socket;
      socket = null;
      if (current) {
        current.onopen = null;
        current.onmessage = null;
        current.onerror = null;
        current.onclose = null;
        try {
          current.close();
        } catch {
          // Ignore close errors during cleanup.
        }
      }
      setStatus("idle");
    },
    getStatus: () => status,
    getLastSeq: () => lastSeq,
    reconnectNow,
  };
}
