import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "@/i18n";
import { ToastProvider } from "@/components/ui/Toast";
import Instances from "./Instances";
import type {
  InstanceView,
  PermissionAction,
  PermissionGroup,
  ServerView,
} from "@/api/types";

const mocks = vi.hoisted(() => ({
  health: vi.fn(),
  permissionGroups: vi.fn(),
  instances: vi.fn(),
  servers: vi.fn(),
  patchInstance: vi.fn(),
  createServer: vi.fn(),
  updateServer: vi.fn(),
  deleteServer: vi.fn(),
  restartInstance: vi.fn(),
  permissionActions: vi.fn(),
  registryAccounts: vi.fn(),
  addRegistryAccount: vi.fn(),
  setRegistryAutoInject: vi.fn(),
}));

vi.mock("@/api/client", () => ({ api: mocks, setCsrfToken: vi.fn() }));

const INSTANCE: InstanceView = {
  id: "main",
  enabled: true,
  uin: 10001,
  nickname: "tester",
  online: true,
  good: true,
  uptimeSec: 12,
  source: "qq",
  httpPort: 3000,
  wsPort: 3001,
  adapters: [],
  messageFormat: "array",
  eventsIn: 0,
  eventsOut: 0,
  actions: 0,
  actionsFailed: 0,
  subscribers: 0,
  instanceConcurrency: { enabled: true, max: 4 },
};

function makeGroup(id: string, name: string): PermissionGroup {
  return {
    id,
    name,
    description: "",
    builtin: id === "default",
    deletable: id !== "default",
    actions: {},
    defaultLimitEnabled: true,
    defaultLimit: { count: 60, window: "1m" },
    defaultConcurrency: { enabled: true, max: 2 },
  };
}

const BASE_SERVER: ServerView = {
  id: "srv1",
  kind: "http",
  role: "Universal",
  name: "主服务",
  host: "127.0.0.1",
  port: 3000,
  path: "/",
  token: "",
  suffix: "",
  enabled: true,
  target: "",
  retrySecond: 0,
  messageFormat: "array",
  report: false,
  reportUrl: "",
  maxPayload: 1048576,
  maxBody: 4194304,
  permissionGroupId: "vip",
  rateLimit: { enabled: true, count: 30, window: "1m" },
  concurrency: { enabled: true, max: 2 },
  status: "ok",
  detail: "listening",
};

function renderPage() {
  return render(
    <LocaleProvider>
      <ToastProvider>
        <MemoryRouter>
          <Instances />
        </MemoryRouter>
      </ToastProvider>
    </LocaleProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.setItem("bf.locale", "zh-CN");
  window.confirm = vi.fn(() => true);
  mocks.health.mockResolvedValue({ ok: true, version: "test", uptimeSec: 0 });
  mocks.permissionActions.mockResolvedValue({ actions: [] as PermissionAction[] });
  mocks.permissionGroups.mockResolvedValue({
    groups: [makeGroup("default", "默认组"), makeGroup("vip", "VIP组")],
    bindings: { mcpPermissionGroupId: "default", serverCounts: {} },
  });
  mocks.instances.mockResolvedValue({ instances: [INSTANCE] });
  mocks.servers.mockResolvedValue({ servers: [BASE_SERVER] });
  mocks.registryAccounts.mockResolvedValue({ accounts: [] });
  mocks.addRegistryAccount.mockResolvedValue({
    account: { uin: 999999999, instanceId: "qq-999999999", autoInject: false },
  });
  mocks.setRegistryAutoInject.mockImplementation((uin: number, autoInject: boolean) =>
    Promise.resolve({
      account: { uin, instanceId: `qq-${uin}`, autoInject },
    }),
  );
  mocks.patchInstance.mockResolvedValue(INSTANCE);
  mocks.createServer.mockResolvedValue({ servers: [BASE_SERVER] });
  mocks.updateServer.mockResolvedValue({ servers: [BASE_SERVER] });
  mocks.deleteServer.mockResolvedValue({ servers: [] });
  mocks.restartInstance.mockResolvedValue(undefined);
});

describe("Instances page permission settings", () => {
  it("shows the bound group name and the QQ instance total concurrency control", async () => {
    renderPage();
    const bound = await screen.findByTestId("server-group-srv1");
    await waitFor(() => expect(bound.textContent).toContain("VIP组"));

    const card = await screen.findByTestId("instance-concurrency-main");
    // The section title sits above the per-instance cards, so assert it on the
    // page and only the rendered value on the card itself.
    expect(screen.getAllByText("QQ 实例总并发").length).toBeGreaterThan(0);
    expect(card.textContent).toContain("上限 4");
    expect(card.textContent).not.toContain("{max}");
    const slider = screen.getByTestId("instance-concurrency-slider-main") as HTMLInputElement;
    expect(slider.min).toBe("1");
    expect(slider.max).toBe("8");
    expect(slider.value).toBe("4");

    fireEvent.change(slider, { target: { value: "6" } });
    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("main", {
        instanceConcurrency: { enabled: true, max: 6 },
      }),
    );

    fireEvent.click(screen.getByTestId("instance-concurrency-enabled-main"));
    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("main", {
        instanceConcurrency: { enabled: false, max: 6 },
      }),
    );
  });

  it("creates a server with the default group and no overrides when nothing is selected", async () => {
    renderPage();
    await screen.findByTestId("instance-concurrency-main");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
    await screen.findByTestId("server-permission-group");
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.createServer).toHaveBeenCalledTimes(1));
    const [instanceID, payload] = mocks.createServer.mock.calls[0] as [string, Record<string, unknown>];
    expect(instanceID).toBe("main");
    expect(payload.permissionGroupId).toBe("default");
    expect(payload.rateLimit).toBeNull();
    expect(payload.concurrency).toBeNull();
  });

  it("creates a server bound to a chosen group with rate and concurrency overrides", async () => {
    renderPage();
    await screen.findByTestId("instance-concurrency-main");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
    const groupSelect = await screen.findByTestId("server-permission-group");
    await screen.findByRole("option", { name: "VIP组" });
    fireEvent.change(groupSelect, { target: { value: "vip" } });

    fireEvent.click(screen.getByTestId("server-rate-override"));
    fireEvent.change(screen.getByTestId("server-rate-slider"), { target: { value: "45" } });

    fireEvent.click(screen.getByTestId("server-concurrency-override"));
    fireEvent.change(screen.getByTestId("server-concurrency-max"), { target: { value: "3" } });

    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.createServer).toHaveBeenCalledTimes(1));
    const [, payload] = mocks.createServer.mock.calls[0] as [string, Record<string, unknown>];
    expect(payload.permissionGroupId).toBe("vip");
    expect(payload.rateLimit).toEqual({ enabled: true, count: 45, window: "1m" });
    expect(payload.concurrency).toEqual({ enabled: true, max: 3 });
  });

  it("sends unlimited override capsules as disabled overrides", async () => {
    renderPage();
    await screen.findByTestId("instance-concurrency-main");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
    await screen.findByTestId("server-permission-group");

    fireEvent.click(screen.getByTestId("server-rate-override"));
    fireEvent.click(screen.getByTestId("server-rate-limit-enabled"));
    fireEvent.click(screen.getByTestId("server-concurrency-override"));
    fireEvent.click(screen.getByTestId("server-concurrency-enabled"));

    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.createServer).toHaveBeenCalledTimes(1));
    const [, payload] = mocks.createServer.mock.calls[0] as [string, Record<string, unknown>];
    expect(payload.rateLimit).toMatchObject({ enabled: false });
    expect(payload.concurrency).toEqual({ enabled: false, max: 2 });
  });

  it("edits the bound group and saves it immediately", async () => {
    renderPage();
    const bound = await screen.findByTestId("server-group-srv1");
    await waitFor(() => expect(bound.textContent).toContain("VIP组"));
    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    const groupSelect = (await screen.findByTestId("server-permission-group")) as HTMLSelectElement;
    expect(groupSelect.value).toBe("vip");
    fireEvent.change(groupSelect, { target: { value: "default" } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.updateServer).toHaveBeenCalledTimes(1));
    const [instanceID, serverID, payload] = mocks.updateServer.mock.calls[0] as [
      string,
      string,
      Record<string, unknown>,
    ];
    expect(instanceID).toBe("main");
    expect(serverID).toBe("srv1");
    expect(payload.permissionGroupId).toBe("default");
    expect(payload.rateLimit).toEqual({ enabled: true, count: 30, window: "1m" });
    expect(payload.concurrency).toEqual({ enabled: true, max: 2 });
  });
});
