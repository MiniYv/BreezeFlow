import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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

function makeInstance(over: Partial<InstanceView> = {}): InstanceView {
  return {
    id: "qq-100001",
    enabled: true,
    autoInject: true,
    uin: 100001,
    nickname: "alpha",
    online: true,
    good: true,
    uptimeSec: 12,
    source: "qq:",
    profileDir: "C:\\prof\\a",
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
    ...over,
  };
}

const FIRST = makeInstance();
const SECOND = makeInstance({
  id: "qq-200002",
  uin: 200002,
  nickname: "beta",
  online: false,
  profileDir: "/prof/b",
  httpPort: 3002,
  wsPort: 3003,
  instanceConcurrency: { enabled: true, max: 2 },
});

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
  instanceId: "qq-200002",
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
  mocks.instances.mockResolvedValue({ instances: [FIRST] });
  mocks.servers.mockResolvedValue({ servers: [BASE_SERVER] });
  mocks.registryAccounts.mockResolvedValue({ accounts: [] });
  mocks.setRegistryAutoInject.mockImplementation((uin: number, autoInject: boolean) =>
    Promise.resolve({ account: { uin, instanceId: `qq-${uin}`, autoInject } }),
  );
  mocks.patchInstance.mockImplementation((id: string, patch: Record<string, unknown>) =>
    Promise.resolve({ ...FIRST, id, ...patch }),
  );
  mocks.createServer.mockResolvedValue({ servers: [BASE_SERVER] });
  mocks.updateServer.mockResolvedValue({ servers: [BASE_SERVER] });
  mocks.deleteServer.mockResolvedValue({ servers: [] });
  mocks.restartInstance.mockResolvedValue(undefined);
});

describe("Instances cards", () => {
  it("renders one small card per QQ account and drops the long account list", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();

    const first = await screen.findByTestId("instance-card-qq-100001");
    const second = await screen.findByTestId("instance-card-qq-200002");

    expect(first.textContent).toContain("alpha");
    expect(first.textContent).toContain("100001");
    expect(first.textContent).toContain("C:\\prof\\a");
    expect(first.textContent).toContain("3000");
    expect(first.textContent).toContain("3001");
    expect(first.textContent).toContain("在线");
    expect(first.textContent).toContain("已注入");

    expect(second.textContent).toContain("beta");
    expect(second.textContent).toContain("200002");
    expect(second.textContent).toContain("/prof/b");
    expect(second.textContent).toContain("3002");
    expect(second.textContent).toContain("3003");
    expect(second.textContent).toContain("离线");
    expect(second.textContent).toContain("未注入");

    // The tall registry account card must be gone from the page.
    expect(screen.queryByTestId("registry-add-uin")).toBeNull();
    expect(screen.queryByText("账号登记")).toBeNull();
    expect(screen.queryByTestId("registry-account-100001")).toBeNull();

    const avatar = first.querySelector("img.rounded-full") as HTMLImageElement | null;
    expect(avatar?.getAttribute("src")).toContain("/api/qq/avatar/100001");
    const secondAvatar = second.querySelector("img.rounded-full") as HTMLImageElement | null;
    expect(secondAvatar?.getAttribute("src")).toContain("/api/qq/avatar/200002");
  });

  it("shows the stopped/disabled badges for a persistently disabled account", async () => {
    const disabled = makeInstance({
      id: "qq-300003",
      uin: 300003,
      nickname: "gamma",
      online: false,
      enabled: false,
      autoInject: false,
      profileDir: "",
    });
    mocks.instances.mockResolvedValue({ instances: [disabled] });
    renderPage();

    const card = await screen.findByTestId("instance-card-qq-300003");
    expect(card.textContent).toContain("已停止");
    expect(card.textContent).toContain("已停用");
    expect(card.textContent).toContain("-");
    expect(within(card).getByTestId("instance-toggle-qq-300003").textContent).toContain("启用");
  });

  it("persistently disables only the clicked account", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();

    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByTestId("instance-toggle-qq-100001"));

    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("qq-100001", {
        enabled: false,
        autoInject: false,
      }),
    );
    await waitFor(() => expect(mocks.setRegistryAutoInject).toHaveBeenCalledWith(100001, false));
    expect(mocks.patchInstance).toHaveBeenCalledTimes(1);
    expect(mocks.restartInstance).not.toHaveBeenCalled();
  });

  it("persistently re-enables a disabled account with autoInject on", async () => {
    const disabled = makeInstance({
      id: "qq-300003",
      uin: 300003,
      nickname: "gamma",
      online: false,
      enabled: false,
      autoInject: false,
    });
    mocks.instances.mockResolvedValue({ instances: [disabled] });
    renderPage();

    await screen.findByTestId("instance-card-qq-300003");
    fireEvent.click(screen.getByTestId("instance-toggle-qq-300003"));

    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("qq-300003", {
        enabled: true,
        autoInject: true,
      }),
    );
    await waitFor(() => expect(mocks.setRegistryAutoInject).toHaveBeenCalledWith(300003, true));
  });

  it("does nothing when the disable confirmation is cancelled", async () => {
    window.confirm = vi.fn(() => false);
    renderPage();

    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByTestId("instance-toggle-qq-100001"));

    expect(window.confirm).toHaveBeenCalledTimes(1);
    expect(mocks.patchInstance).not.toHaveBeenCalled();
    expect(mocks.setRegistryAutoInject).not.toHaveBeenCalled();
  });

  it("still persists the instance disable when the registry mirror fails", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST] });
    mocks.setRegistryAutoInject.mockRejectedValue(new Error("not registered"));
    renderPage();

    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByTestId("instance-toggle-qq-100001"));

    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("qq-100001", {
        enabled: false,
        autoInject: false,
      }),
    );
    expect(mocks.setRegistryAutoInject).toHaveBeenCalledWith(100001, false);
  });

  it("restarts only the chosen account", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();

    await screen.findByTestId("instance-card-qq-200002");
    fireEvent.click(screen.getByTestId("instance-restart-qq-200002"));

    await waitFor(() => expect(mocks.restartInstance).toHaveBeenCalledWith("qq-200002"));
    expect(mocks.restartInstance).toHaveBeenCalledTimes(1);
    expect(mocks.restartInstance).not.toHaveBeenCalledWith("qq-100001");
    expect(mocks.patchInstance).not.toHaveBeenCalled();
  });
});

describe("Instances per-account concurrency", () => {
  it("keeps an independent concurrency limit per account", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();

    const first = await screen.findByTestId("instance-concurrency-qq-100001");
    const second = await screen.findByTestId("instance-concurrency-qq-200002");
    expect(first.textContent).toContain("上限 4");
    expect(second.textContent).toContain("上限 2");
    expect(screen.queryByText("QQ 实例总并发")).toBeNull();

    const firstSlider = screen.getByTestId(
      "instance-concurrency-slider-qq-100001",
    ) as HTMLInputElement;
    const secondSlider = screen.getByTestId(
      "instance-concurrency-slider-qq-200002",
    ) as HTMLInputElement;
    expect(firstSlider.min).toBe("1");
    expect(firstSlider.max).toBe("8");
    expect(firstSlider.value).toBe("4");
    expect(secondSlider.value).toBe("2");

    fireEvent.change(secondSlider, { target: { value: "6" } });
    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("qq-200002", {
        instanceConcurrency: { enabled: true, max: 6 },
      }),
    );
    expect(mocks.patchInstance).not.toHaveBeenCalledWith("qq-100001", expect.anything());

    fireEvent.click(screen.getByTestId("instance-concurrency-enabled-qq-100001"));
    await waitFor(() =>
      expect(mocks.patchInstance).toHaveBeenCalledWith("qq-100001", {
        instanceConcurrency: { enabled: false, max: 4 },
      }),
    );
  });
});

describe("Instances server form and binding", () => {
  it("lists only OneBot permission groups in the server form", async () => {
    const mcp = { ...makeGroup("mcp-default", "默认组"), protocol: "mcp" as const };
    mocks.permissionGroups.mockResolvedValue({
      groups: [makeGroup("default", "默认组"), makeGroup("vip", "VIP组"), mcp],
    });
    renderPage();
    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
    const select = (await screen.findByTestId("server-permission-group")) as HTMLSelectElement;
    const options = Array.from(select.options).map((o) => ({ value: o.value, text: o.text }));
    expect(options.some((o) => o.value === "mcp-default")).toBe(false);
    expect(options.filter((o) => o.text === "默认组")).toHaveLength(1);
  });

  it("shows the bound group name and omits the old instance binding row", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();

    const bound = await screen.findByTestId("server-group-srv1");
    await waitFor(() => expect(bound.textContent).toContain("VIP组"));
    expect(screen.queryByTestId("server-instance-srv1")).toBeNull();
    expect(screen.queryByText(/绑定实例/)).toBeNull();
    expect(screen.queryByText(/不绑定/)).toBeNull();
  });

  it("binds a new server to the selected account without a nested selector", async () => {
    renderPage();
    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
    expect(screen.queryByTestId("server-bind-instance")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.createServer).toHaveBeenCalledTimes(1));
    const [instanceID, payload] = mocks.createServer.mock.calls[0] as [
      string,
      Record<string, unknown>,
    ];
    expect(instanceID).toBe("qq-100001");
    expect(payload.permissionGroupId).toBe("default");
    expect(payload.instanceId).toBe("qq-100001");
    expect(payload.rateLimit).toBeNull();
    expect(payload.concurrency).toBeNull();
  });

  it("switching the account owner scopes the server to that account", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();
    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.change(screen.getByTestId("server-owner-select"), { target: { value: "qq-200002" } });
    fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
    expect(screen.queryByTestId("server-bind-instance")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.createServer).toHaveBeenCalledTimes(1));
    const [instanceID, payload] = mocks.createServer.mock.calls[0] as [string, Record<string, unknown>];
    expect(instanceID).toBe("qq-200002");
    expect(payload.instanceId).toBe("qq-200002");
  });

  it("keeps an edited server bound to the owning account", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();
    await screen.findByTestId("server-group-srv1");
    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    expect(screen.queryByTestId("server-bind-instance")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.updateServer).toHaveBeenCalledTimes(1));
    const [instanceID, serverID, payload] = mocks.updateServer.mock.calls[0] as [
      string,
      string,
      Record<string, unknown>,
    ];
    expect(instanceID).toBe("qq-100001");
    expect(serverID).toBe("srv1");
    expect(payload.instanceId).toBe("qq-100001");
    expect(payload.permissionGroupId).toBe("vip");
    expect(payload.rateLimit).toEqual({ enabled: true, count: 30, window: "1m" });
    expect(payload.concurrency).toEqual({ enabled: true, max: 2 });
  });

  it("switches the owner instance and reloads its server list", async () => {
    mocks.instances.mockResolvedValue({ instances: [FIRST, SECOND] });
    renderPage();
    const ownerSelect = (await screen.findByTestId("server-owner-select")) as HTMLSelectElement;
    expect(ownerSelect.value).toBe("qq-100001");
    await waitFor(() => expect(mocks.servers).toHaveBeenCalledWith("qq-100001"));

    fireEvent.change(ownerSelect, { target: { value: "qq-200002" } });
    await waitFor(() => expect(mocks.servers).toHaveBeenCalledWith("qq-200002"));
  });

  it("creates a server with the default group and no overrides when nothing is selected", async () => {
    renderPage();
    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
    await screen.findByTestId("server-permission-group");
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(mocks.createServer).toHaveBeenCalledTimes(1));
    const [instanceID, payload] = mocks.createServer.mock.calls[0] as [
      string,
      Record<string, unknown>,
    ];
    expect(instanceID).toBe("qq-100001");
    expect(payload.permissionGroupId).toBe("default");
    expect(payload.rateLimit).toBeNull();
    expect(payload.concurrency).toBeNull();
  });

  it("creates a server bound to a chosen group with rate and concurrency overrides", async () => {
    renderPage();
    await screen.findByTestId("instance-card-qq-100001");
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
    await screen.findByTestId("instance-card-qq-100001");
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
    expect(instanceID).toBe("qq-100001");
    expect(serverID).toBe("srv1");
    expect(payload.permissionGroupId).toBe("default");
    expect(payload.rateLimit).toEqual({ enabled: true, count: 30, window: "1m" });
    expect(payload.concurrency).toEqual({ enabled: true, max: 2 });
  });
});

describe("Instances token generator control", () => {
  it("is an icon-only button at the right of the token input and fills a strong token", async () => {
    renderPage();
    await screen.findByTestId("instance-card-qq-100001");
    fireEvent.click(screen.getByRole("button", { name: "添加服务" }));

    const tokenInput = (await screen.findByTestId("server-token")) as HTMLInputElement;
    const generate = screen.getByTestId("server-token-generate");
    expect(generate.tagName).toBe("BUTTON");
    expect(generate.textContent).toBe("");
    expect(generate.querySelector("svg")).not.toBeNull();
    expect(generate.getAttribute("aria-label")).toBe("自动生成强密钥");
    expect(generate.getAttribute("title")).toBe("自动生成强密钥");

    fireEvent.click(generate);
    await waitFor(() => expect(tokenInput.value.length).toBe(43));
    expect(tokenInput.value).toMatch(/^[A-Za-z0-9_-]{43}$/);
  });
});
