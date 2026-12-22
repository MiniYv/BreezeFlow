import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  backoffDelay,
  buildSocketUrl,
  createCommunityRealtime,
  resolveSocketBase,
  type RealtimeEvent,
  type RealtimeStatus,
} from "./communityRealtime";

class FakeSocket {
  static instances: FakeSocket[] = [];
  url: string;
  readyState = 0;
  sent: string[] = [];
  closed = false;
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    FakeSocket.instances.push(this);
  }
  send(data: string) {
    this.sent.push(data);
  }
  close() {
    this.closed = true;
    this.readyState = 3;
  }
  open() {
    this.readyState = 1;
    this.onopen?.(new Event("open"));
  }
  emit(data: unknown) {
    this.onmessage?.({ data } as MessageEvent);
  }
  drop() {
    this.readyState = 3;
    this.onclose?.(new Event("close") as CloseEvent);
  }
}

const FakeCtor = FakeSocket as unknown as typeof WebSocket;

function sentJson(socket: FakeSocket): Record<string, unknown>[] {
  return socket.sent.map((item) => JSON.parse(item) as Record<string, unknown>);
}

function makeHandle(extra: Partial<Parameters<typeof createCommunityRealtime>[0]> = {}) {
  const events: RealtimeEvent[] = [];
  const statuses: RealtimeStatus[] = [];
  const onPoll = vi.fn();
  const onBinary = vi.fn();
  const handle = createCommunityRealtime({
    url: "wss://community.invalid/api/v1/community/ws",
    token: "tok",
    WebSocketImpl: FakeCtor,
    random: () => 0,
    backoffBaseMs: 100,
    backoffMaxMs: 400,
    onEvent: (event) => events.push(event),
    onStatus: (status) => statuses.push(status),
    onPoll,
    onBinary,
    ...extra,
  });
  return { handle, events, statuses, onPoll, onBinary };
}

beforeEach(() => {
  FakeSocket.instances = [];
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("communityRealtime helpers", () => {
  it("computes capped exponential backoff with jitter", () => {
    expect(backoffDelay(0, () => 0)).toBe(1000);
    expect(backoffDelay(1, () => 0)).toBe(2000);
    expect(backoffDelay(2, () => 0)).toBe(4000);
    expect(backoffDelay(3, () => 0)).toBe(8000);
    expect(backoffDelay(10, () => 0)).toBe(30000);
    expect(backoffDelay(0, () => 1)).toBe(1200);
    expect(backoffDelay(10, () => 1)).toBe(30000);
  });

  it("builds a socket url with an encoded token", () => {
    expect(buildSocketUrl("wss://x.invalid/ws", "a b")).toBe("wss://x.invalid/ws?token=a%20b");
    expect(buildSocketUrl("wss://x.invalid/ws?x=1", "t")).toBe("wss://x.invalid/ws?x=1&token=t");
  });

  it("resolves same-origin relative ws paths using the panel scheme and host", () => {
    expect(resolveSocketBase("/api/community/ws", { protocol: "http:", host: "127.0.0.1:9420" })).toBe(
      "ws://127.0.0.1:9420/api/community/ws",
    );
    expect(resolveSocketBase("/api/community/ws", { protocol: "https:", host: "panel.example" })).toBe(
      "wss://panel.example/api/community/ws",
    );
    expect(resolveSocketBase("wss://portal.example/api/v1/community/ws", { protocol: "http:", host: "x" })).toBe(
      "wss://portal.example/api/v1/community/ws",
    );
    expect(resolveSocketBase("ws://portal.example/ws", null)).toBe("ws://portal.example/ws");
    expect(resolveSocketBase("", { protocol: "http:", host: "x" })).toBe("");
  });
});

describe("communityRealtime connection", () => {
  it("connects with the token query, resumes lastSeq and reports connected", () => {
    const { handle, statuses } = makeHandle({ lastSeq: 7 });
    expect(FakeSocket.instances).toHaveLength(1);
    const socket = FakeSocket.instances[0];
    expect(socket.url).toBe("wss://community.invalid/api/v1/community/ws?token=tok");
    expect(statuses).toContain("connecting");
    socket.open();
    expect(sentJson(socket)).toEqual([{ type: "resume", lastSeq: 7 }]);
    expect(statuses[statuses.length - 1]).toBe("connected");
    expect(handle.getStatus()).toBe("connected");
    handle.stop();
  });

  it("connects a relative same-origin path through the panel host with the token query", () => {
    const { handle } = makeHandle({ url: "/api/community/ws" });
    const socket = FakeSocket.instances[0];
    const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
    expect(socket.url).toBe(`${scheme}//${window.location.host}/api/community/ws?token=tok`);
    handle.stop();
  });

  it("delivers text events, ignores pong, tracks seq and forwards binary frames", () => {
    const { handle, events, onBinary } = makeHandle();
    const socket = FakeSocket.instances[0];
    socket.open();
    socket.emit(JSON.stringify({ type: "post.created", seq: 3, data: { id: "p1" } }));
    socket.emit(JSON.stringify({ type: "pong" }));
    socket.emit(JSON.stringify({ type: "notification.created", seq: 5 }));
    socket.emit(JSON.stringify("broken"));
    const binary = new ArrayBuffer(4);
    socket.emit(binary);
    expect(events.map((event) => event.type)).toEqual(["post.created", "notification.created"]);
    expect(handle.getLastSeq()).toBe(5);
    expect(onBinary).toHaveBeenCalledWith(binary);
    handle.stop();
  });

  it("sends heartbeat pings and reconnects when pong is missing", () => {
    const { handle, statuses } = makeHandle({ heartbeatMs: 1000, pongTimeoutMs: 500 });
    const first = FakeSocket.instances[0];
    first.open();
    vi.advanceTimersByTime(1000);
    expect(sentJson(first)).toContainEqual({ type: "ping" });
    // Reply with pong: the link stays open.
    first.emit(JSON.stringify({ type: "pong" }));
    vi.advanceTimersByTime(500);
    expect(first.closed).toBe(false);
    // Now go silent: the next ping times out and drops the socket.
    vi.advanceTimersByTime(500);
    first.emit(JSON.stringify({ type: "pong" }));
    vi.advanceTimersByTime(1000);
    vi.advanceTimersByTime(500);
    expect(first.closed).toBe(true);
    expect(statuses).toContain("reconnecting");
    vi.advanceTimersByTime(100);
    expect(FakeSocket.instances).toHaveLength(2);
    handle.stop();
  });

  it("reconnects with backoff and resumes from the last seen seq", () => {
    const { handle, statuses } = makeHandle();
    const first = FakeSocket.instances[0];
    first.open();
    first.emit(JSON.stringify({ type: "post.created", seq: 11, data: {} }));
    first.drop();
    expect(statuses[statuses.length - 1]).toBe("reconnecting");
    // First retry after 100ms.
    vi.advanceTimersByTime(99);
    expect(FakeSocket.instances).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(FakeSocket.instances).toHaveLength(2);
    const second = FakeSocket.instances[1];
    second.open();
    expect(sentJson(second)).toContainEqual({ type: "resume", lastSeq: 11 });
    expect(handle.getStatus()).toBe("connected");
    handle.stop();
  });

  it("reconnects immediately when the browser comes back online or the tab is visible", () => {
    const { handle } = makeHandle({ backoffBaseMs: 5000, backoffMaxMs: 30000 });
    const first = FakeSocket.instances[0];
    first.open();
    first.drop();
    window.dispatchEvent(new Event("online"));
    expect(FakeSocket.instances).toHaveLength(2);
    const second = FakeSocket.instances[1];
    second.drop();
    document.dispatchEvent(new Event("visibilitychange"));
    expect(FakeSocket.instances).toHaveLength(3);
    handle.stop();
  });

  it("falls back to polling when WebSocket is unavailable", () => {
    const { handle, statuses, onPoll } = makeHandle({
      WebSocketImpl: null,
      pollMs: 1000,
    });
    expect(FakeSocket.instances).toHaveLength(0);
    expect(handle.getStatus()).toBe("polling");
    expect(statuses).toContain("polling");
    vi.advanceTimersByTime(1000);
    expect(onPoll).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(1000);
    expect(onPoll).toHaveBeenCalledTimes(2);
    handle.stop();
    vi.advanceTimersByTime(5000);
    expect(onPoll).toHaveBeenCalledTimes(2);
  });

  it("enters polling after repeated connection failures", () => {
    class ThrowingSocket {
      constructor() {
        throw new Error("blocked");
      }
    }
    const onPoll = vi.fn();
    const statuses: RealtimeStatus[] = [];
    const handle = createCommunityRealtime({
      url: "wss://community.invalid/ws",
      token: "tok",
      WebSocketImpl: ThrowingSocket as unknown as typeof WebSocket,
      random: () => 0,
      backoffBaseMs: 100,
      backoffMaxMs: 400,
      pollMs: 500,
      fallbackAfter: 2,
      onEvent: () => undefined,
      onStatus: (status) => statuses.push(status),
      onPoll,
    });
    vi.advanceTimersByTime(100);
    vi.advanceTimersByTime(200);
    expect(statuses).toContain("polling");
    vi.advanceTimersByTime(500);
    expect(onPoll).toHaveBeenCalledTimes(1);
    handle.stop();
  });

  it("stop closes the socket, clears timers and detaches listeners", () => {
    const { handle, onPoll } = makeHandle({ pollMs: 500, WebSocketImpl: null });
    handle.stop();
    expect(handle.getStatus()).toBe("idle");
    vi.advanceTimersByTime(2000);
    expect(onPoll).not.toHaveBeenCalled();
  });
});
