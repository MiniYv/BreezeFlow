import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { LocaleProvider } from "@/i18n";
import { ToastProvider } from "@/components/ui/Toast";
import Permissions from "./Permissions";
import type { PermissionAction, PermissionBindings, PermissionGroup } from "@/api/types";

const mocks = vi.hoisted(() => ({
  health: vi.fn(),
  permissionActions: vi.fn(),
  permissionGroups: vi.fn(),
  updatePermissionGroup: vi.fn(),
  createPermissionGroup: vi.fn(),
  deletePermissionGroup: vi.fn(),
  setMCPPermissionGroup: vi.fn(),
}));

vi.mock("@/api/client", () => ({
  api: mocks,
  setCsrfToken: vi.fn(),
  ApiError: class ApiError extends Error {
    status: number;
    constructor(message: string, status: number) {
      super(message);
      this.status = status;
    }
  },
}));

const ACTIONS: PermissionAction[] = [
  { name: "get_login_info", category: "info", summary: "login info", locked: true },
  { name: "get_status", category: "info", summary: "status", locked: true },
  { name: "get_friend_list", category: "contact", summary: "friend list", locked: false },
  { name: "send_group_msg", category: "message", summary: "send group message", locked: false },
  { name: "delete_msg", category: "message", summary: "delete message", locked: false },
];

function makeGroup(overrides: Partial<PermissionGroup> = {}): PermissionGroup {
  return {
    id: "default",
    protocol: "onebot",
    name: "默认组",
    description: "",
    builtin: true,
    deletable: false,
    actions: {
      get_login_info: {
        enabled: true,
        inheritLimit: false,
        limitEnabled: false,
        limit: { count: 0, window: "" },
      },
      get_status: {
        enabled: true,
        inheritLimit: false,
        limitEnabled: false,
        limit: { count: 0, window: "" },
      },
      get_friend_list: {
        enabled: true,
        inheritLimit: true,
        limitEnabled: true,
        limit: { count: 30, window: "1m" },
      },
      send_group_msg: {
        enabled: true,
        inheritLimit: false,
        limitEnabled: true,
        limit: { count: 30, window: "1m" },
      },
      delete_msg: {
        enabled: true,
        inheritLimit: true,
        limitEnabled: true,
        limit: { count: 10, window: "1m" },
      },
    },
    defaultLimitEnabled: true,
    defaultLimit: { count: 60, window: "1m" },
    defaultConcurrency: { enabled: true, max: 2 },
    ...overrides,
  };
}

function makeCustomGroup(overrides: Partial<PermissionGroup> = {}): PermissionGroup {
  return {
    ...makeGroup(),
    id: "custom-1",
    protocol: "onebot",
    name: "自定义组",
    builtin: false,
    deletable: true,
    ...overrides,
  };
}

function makeMCPGroup(overrides: Partial<PermissionGroup> = {}): PermissionGroup {
  return {
    ...makeGroup(),
    id: "mcp-default",
    protocol: "mcp",
    name: "MCP 默认组",
    ...overrides,
  };
}

function makeMCPCustom(overrides: Partial<PermissionGroup> = {}): PermissionGroup {
  return {
    ...makeMCPGroup(),
    id: "mcp-custom-1",
    protocol: "mcp",
    name: "MCP 自定义组",
    builtin: false,
    deletable: true,
    ...overrides,
  };
}

const BINDINGS: PermissionBindings = {
  mcpPermissionGroupId: "mcp-default",
  serverCounts: { default: 1, "custom-1": 2 },
};

function renderPage() {
  return render(
    <LocaleProvider>
      <ToastProvider>
        <MemoryRouter>
          <Permissions />
        </MemoryRouter>
      </ToastProvider>
    </LocaleProvider>,
  );
}

async function waitForDefaultGroup() {
  await screen.findByTestId("group-item-default");
  await waitFor(() => expect(screen.getByTestId("action-enabled-get_login_info")).toBeTruthy());
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.setItem("bf.locale", "zh-CN");
  mocks.health.mockResolvedValue({ ok: true, version: "test", uptimeSec: 0 });
  mocks.permissionActions.mockResolvedValue({ actions: ACTIONS });
  mocks.permissionGroups.mockResolvedValue({
    groups: [makeGroup(), makeCustomGroup(), makeMCPGroup(), makeMCPCustom()],
    bindings: BINDINGS,
  });
  mocks.updatePermissionGroup.mockImplementation((_id: string, group: PermissionGroup) =>
    Promise.resolve({ group, bindings: BINDINGS }),
  );
  mocks.createPermissionGroup.mockResolvedValue({
    group: makeCustomGroup({ id: "custom-2", name: "新权限组" }),
    bindings: BINDINGS,
  });
  mocks.deletePermissionGroup.mockResolvedValue({ ok: true, bindings: BINDINGS });
  mocks.setMCPPermissionGroup.mockImplementation((permissionGroupId: string) =>
    Promise.resolve({ enabled: true, permissionGroupId }),
  );
});

describe("Permissions page", () => {
  it("loads the default group with all selectable actions checked and locked actions gray", async () => {
    renderPage();
    await waitForDefaultGroup();

    const lockedRow = screen.getByTestId("action-row-get_login_info");
    expect(lockedRow.getAttribute("data-locked")).toBe("true");
    expect(lockedRow.className).toContain("text-flow-mute");
    const lockedCheck = screen.getByTestId("action-enabled-get_login_info") as HTMLInputElement;
    expect(lockedCheck.checked).toBe(true);
    expect(lockedCheck.disabled).toBe(true);
    expect(screen.getByTestId("action-limit-locked-get_login_info")).toBeTruthy();
    expect(screen.queryByTestId("action-limit-enabled-get_login_info")).toBeNull();
    expect((screen.getByTestId("action-get_login_info-slider") as HTMLInputElement).disabled).toBe(true);

    for (const name of ["get_friend_list", "send_group_msg", "delete_msg"]) {
      const check = screen.getByTestId(`action-enabled-${name}`) as HTMLInputElement;
      expect(check.checked).toBe(true);
      expect(check.disabled).toBe(false);
    }
  });

  it("disables deleting the default group but allows deleting a custom group", async () => {
    renderPage();
    await waitForDefaultGroup();
    expect((screen.getByTestId("group-delete") as HTMLButtonElement).disabled).toBe(true);

    fireEvent.click(screen.getByTestId("group-item-custom-1"));
    expect((screen.getByTestId("group-delete") as HTMLButtonElement).disabled).toBe(false);
  });

  it("adds a group through the modal add button", async () => {
    renderPage();
    await waitForDefaultGroup();
    // The add button opens a modal; nothing is created before confirming.
    fireEvent.click(screen.getByTestId("group-add"));
    expect(mocks.createPermissionGroup).not.toHaveBeenCalled();
    fireEvent.change(screen.getByTestId("group-add-name"), { target: { value: "新权限组" } });
    fireEvent.click(screen.getByTestId("group-add-submit"));
    await waitFor(() =>
      expect(mocks.createPermissionGroup).toHaveBeenCalledWith("新权限组", "", "onebot"),
    );
    expect(await screen.findByTestId("group-item-custom-2")).toBeTruthy();
    expect((screen.getByTestId("group-name") as HTMLInputElement).value).toBe("新权限组");
  });

  it("rejects an empty group name in the modal", async () => {
    renderPage();
    await waitForDefaultGroup();
    fireEvent.click(screen.getByTestId("group-add"));
    fireEvent.click(screen.getByTestId("group-add-submit"));
    expect(mocks.createPermissionGroup).not.toHaveBeenCalled();
  });

  it("patches immediately when an action checkbox is unchecked", async () => {
    renderPage();
    await waitForDefaultGroup();
    fireEvent.click(screen.getByTestId("action-enabled-send_group_msg"));
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    const [id, group] = mocks.updatePermissionGroup.mock.calls[0] as [string, PermissionGroup];
    expect(id).toBe("default");
    expect(group.actions.send_group_msg.enabled).toBe(false);
    expect((screen.getByTestId("action-enabled-send_group_msg") as HTMLInputElement).checked).toBe(false);
  });

  it("rolls back an immediate toggle when the PATCH fails", async () => {
    renderPage();
    await waitForDefaultGroup();
    mocks.updatePermissionGroup.mockRejectedValueOnce(new Error("boom"));
    const check = screen.getByTestId("action-enabled-send_group_msg") as HTMLInputElement;
    expect(check.checked).toBe(true);
    fireEvent.click(check);
    await waitFor(() => expect(check.checked).toBe(true));
    expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("action-enabled-send_group_msg")).toBeTruthy();
  });

  it("turns the limit capsule off to unlimited, grays the slider and patches", async () => {
    // A custom limit is only editable when the action does not inherit the
    // group default, so start from a non-inheriting entry.
    const own = makeGroup();
    own.actions.get_friend_list = {
      enabled: true,
      inheritLimit: false,
      limitEnabled: true,
      limit: { count: 30, window: "1m" },
    };
    mocks.permissionGroups.mockResolvedValue({ groups: [own], bindings: BINDINGS });
    renderPage();
    await waitForDefaultGroup();
    const slider = screen.getByTestId("action-get_friend_list-slider") as HTMLInputElement;
    expect(slider.disabled).toBe(false);
    fireEvent.click(screen.getByTestId("action-limit-enabled-get_friend_list"));
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    const [, group] = mocks.updatePermissionGroup.mock.calls[0] as [string, PermissionGroup];
    expect(group.actions.get_friend_list.limitEnabled).toBe(false);
    expect(slider.disabled).toBe(true);
    expect(screen.getByTestId("action-effective-get_friend_list").textContent).toContain("不限流");
  });

  it("shows actions missing from the group as unchecked", async () => {
    const sparse = makeGroup();
    delete sparse.actions.delete_msg;
    mocks.permissionGroups.mockResolvedValue({ groups: [sparse], bindings: BINDINGS });
    renderPage();
    await waitForDefaultGroup();
    expect((screen.getByTestId("action-enabled-delete_msg") as HTMLInputElement).checked).toBe(false);
  });

  it("grays the group default limit slider when its capsule is off", async () => {
    renderPage();
    await waitForDefaultGroup();
    const slider = screen.getByTestId("group-default-limit-slider") as HTMLInputElement;
    expect(slider.disabled).toBe(false);
    expect(slider.min).toBe("5");
    expect(slider.max).toBe("60");
    fireEvent.click(screen.getByTestId("group-default-limit-enabled"));
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    const [, group] = mocks.updatePermissionGroup.mock.calls[0] as [string, PermissionGroup];
    expect(group.defaultLimitEnabled).toBe(false);
    expect(slider.disabled).toBe(true);
  });

  it("patches when the inherit group limit switch is toggled", async () => {
    renderPage();
    await waitForDefaultGroup();
    fireEvent.click(screen.getByTestId("action-inherit-send_group_msg"));
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    const [, group] = mocks.updatePermissionGroup.mock.calls[0] as [string, PermissionGroup];
    expect(group.actions.send_group_msg.inheritLimit).toBe(true);
  });

  it("uses minute, hour and day slider ranges and saves the converted unit on confirm", async () => {
    renderPage();
    await waitForDefaultGroup();
    const slider = () => screen.getByTestId("action-send_group_msg-slider") as HTMLInputElement;
    expect(slider().min).toBe("5");
    expect(slider().max).toBe("60");
    expect(slider().step).toBe("1");

    fireEvent.change(screen.getByTestId("action-send_group_msg-unit"), { target: { value: "1h" } });
    expect(slider().min).toBe("300");
    expect(slider().max).toBe("3600");
    expect(slider().step).toBe("60");
    expect(slider().value).toBe("1800");

    fireEvent.change(screen.getByTestId("action-send_group_msg-unit"), { target: { value: "1d" } });
    expect(slider().min).toBe("7200");
    expect(slider().max).toBe("86400");
    expect(slider().step).toBe("1440");
    expect(slider().value).toBe("43200");

    expect(mocks.updatePermissionGroup).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("group-save"));
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    const [, group] = mocks.updatePermissionGroup.mock.calls[0] as [string, PermissionGroup];
    expect(group.actions.send_group_msg.limit).toEqual({ count: 43200, window: "1d" });
  });

  it("keeps the endpoint default concurrency between 1 and 4 and toggles it off as unlimited", async () => {
    renderPage();
    await waitForDefaultGroup();
    const slider = screen.getByTestId("group-default-concurrency-slider") as HTMLInputElement;
    expect(slider.min).toBe("1");
    expect(slider.max).toBe("4");
    expect(slider.value).toBe("2");
    expect(screen.queryByTestId("group-instance-concurrency-slider")).toBeNull();
    fireEvent.click(screen.getByTestId("group-default-concurrency-enabled"));
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    const [, group] = mocks.updatePermissionGroup.mock.calls[0] as [string, PermissionGroup];
    expect(group.defaultConcurrency.enabled).toBe(false);
  });

  it("shows a strong warning when all selectable actions are off but still saves", async () => {
    const allOff = makeGroup({
      actions: Object.fromEntries(
        ACTIONS.map((action) => [
          action.name,
          {
            enabled: action.locked,
            inheritLimit: true,
            limitEnabled: true,
            limit: { count: 60, window: "1m" },
          },
        ]),
      ),
    });
    mocks.permissionGroups.mockResolvedValue({ groups: [allOff], bindings: BINDINGS });
    renderPage();
    await waitForDefaultGroup();
    expect(await screen.findByTestId("permissions-empty-warning")).toBeTruthy();
    const save = screen.getByTestId("group-save") as HTMLButtonElement;
    expect(save.disabled).toBe(false);
    fireEvent.click(save);
    await waitFor(() => expect(mocks.updatePermissionGroup).toHaveBeenCalledTimes(1));
    expect((screen.getByTestId("action-enabled-get_login_info") as HTMLInputElement).checked).toBe(true);
  });

  it("selects the MCP permission group from the MCP tab dropdown", async () => {
    renderPage();
    await waitForDefaultGroup();
    fireEvent.click(screen.getByTestId("tab-mcp"));
    expect(await screen.findByTestId("group-item-mcp-default")).toBeTruthy();
    expect(screen.queryByTestId("group-item-default")).toBeNull();
    expect(screen.getByTestId("group-item-mcp-custom-1")).toBeTruthy();
    expect(screen.queryByTestId("group-item-custom-1")).toBeNull();
    fireEvent.click(screen.getByTestId("group-menu-button"));
    fireEvent.click(screen.getByTestId("group-item-mcp-custom-1"));
    await waitFor(() =>
      expect(mocks.setMCPPermissionGroup).toHaveBeenCalledWith("mcp-custom-1"),
    );
    expect((screen.getByTestId("group-name") as HTMLInputElement).value).toBe("MCP 自定义组");
  });

  it("switches between the three unit tabs", async () => {
    renderPage();
    await waitForDefaultGroup();
    fireEvent.click(screen.getByTestId("tab-mcp"));
    expect(await screen.findByTestId("group-item-mcp-default")).toBeTruthy();
    fireEvent.click(screen.getByTestId("tab-event"));
    expect(await screen.findByTestId("event-filter-enabled")).toBeTruthy();
    fireEvent.click(screen.getByTestId("tab-onebot"));
    expect(await screen.findByTestId("group-item-default")).toBeTruthy();
  });

  it("paginates the action list with ellipsis and prev/next", async () => {
    const many: PermissionAction[] = Array.from({ length: 72 }, (_, i) => ({
      name: `action_${String(i).padStart(2, "0")}`,
      category: "test",
      summary: `action ${i}`,
      locked: false,
    }));
    mocks.permissionActions.mockResolvedValue({ actions: many });
    const group = makeGroup();
    for (const a of many) {
      group.actions[a.name] = {
        enabled: true,
        inheritLimit: true,
        limitEnabled: true,
        limit: { count: 30, window: "1m" },
      };
    }
    mocks.permissionGroups.mockResolvedValue({
      groups: [group, makeCustomGroup(), makeMCPGroup(), makeMCPCustom()],
      bindings: BINDINGS,
    });
    renderPage();
    await screen.findByTestId("group-item-default");
    const rows = screen.getAllByTestId(/^action-row-/);
    expect(rows.length).toBe(12);
    expect(screen.getByTestId("page-ellipsis")).toBeTruthy();
    expect(screen.getByTestId("page-6")).toBeTruthy();
    fireEvent.click(screen.getByTestId("page-next"));
    await waitFor(() => expect(screen.getByTestId("page-2").getAttribute("aria-current")).toBe("page"));
    fireEvent.click(screen.getByTestId("page-6"));
    await waitFor(() => expect(screen.getByTestId("page-6").getAttribute("aria-current")).toBe("page"));
    const lastPageRows = screen.getAllByTestId(/^action-row-/);
    expect(lastPageRows.length).toBe(12);
    fireEvent.click(screen.getByTestId("page-prev"));
    await waitFor(() => expect(screen.getByTestId("page-5").getAttribute("aria-current")).toBe("page"));
  });

  it("deletes a bound custom group after confirmation", async () => {
    window.confirm = vi.fn(() => true);
    renderPage();
    await waitForDefaultGroup();
    fireEvent.click(screen.getByTestId("group-item-custom-1"));
    fireEvent.click(screen.getByTestId("group-delete"));
    await waitFor(() => expect(mocks.deletePermissionGroup).toHaveBeenCalledWith("custom-1", true));
    expect(await screen.findByTestId("group-item-default")).toBeTruthy();
  });

  it("renders all three languages", async () => {
    const first = renderPage();
    await waitForDefaultGroup();
    // The title also appears in the sidebar nav, so assert on presence only.
    expect(screen.getAllByText("权限管理").length).toBeGreaterThan(0);
    expect(screen.getByTestId("group-add").textContent).toContain("添加权限组");
    first.unmount();

    localStorage.setItem("bf.locale", "en-US");
    const second = renderPage();
    await waitForDefaultGroup();
    expect(screen.getAllByText("Permissions").length).toBeGreaterThan(0);
    expect(screen.getByTestId("group-add").textContent).toContain("Add permission group");
    second.unmount();

    localStorage.setItem("bf.locale", "ja-JP");
    renderPage();
    await waitForDefaultGroup();
    expect(screen.getAllByText("権限管理").length).toBeGreaterThan(0);
    expect(screen.getByTestId("group-add").textContent).toContain("権限グループを追加");
  });
});
