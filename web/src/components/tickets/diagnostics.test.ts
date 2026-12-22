import { beforeEach, describe, expect, it, vi } from "vitest";
import { collectDiagnostics } from "./diagnostics";

const mocks = vi.hoisted(() => ({ state: vi.fn(), system: vi.fn(), logs: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { state: mocks.state, system: mocks.system, logs: mocks.logs } }));

const INFO = { id: 1, time: 1766400000, level: "info", scope: "instance", msg: "recent info" };

describe("collectDiagnostics", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.state.mockResolvedValue({ version: "0.4.0", instances: [{ id: "first-empty" }, { id: "second" }] });
    mocks.system.mockResolvedValue({ os: "Windows" });
  });

  it("reads all instances and falls back to recent info when no warn/error exists", async () => {
    mocks.logs.mockImplementation((_id: string, level: string) =>
      Promise.resolve({ logs: level === "info" ? [INFO] : [] }),
    );
    const payload = await collectDiagnostics("zh-CN");
    expect(mocks.logs).toHaveBeenCalledWith("all", "warn", 100);
    expect(mocks.logs).toHaveBeenCalledWith("all", "error", 100);
    expect(mocks.logs).toHaveBeenCalledWith("all", "info", 50);
    expect(payload.logs).toHaveLength(1);
    expect(payload.logs[0].msg).toBe("recent info");
  });
});
