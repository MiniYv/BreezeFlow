import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { InstanceScopeProvider, resolveInstanceId, useInstanceScope } from "./useInstanceScope";
import type { InstanceView } from "@/api/types";

function makeInstance(id: string): InstanceView {
  return {
    id,
    enabled: true,
    uin: 100001,
    nickname: "fake",
    online: true,
    good: true,
    uptimeSec: 0,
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
  };
}

function Probe() {
  const { instanceId, setInstanceId } = useInstanceScope();
  return (
    <button onClick={() => setInstanceId("qq-200002")}>
      current:{instanceId}
    </button>
  );
}

beforeEach(() => {
  localStorage.clear();
});

describe("useInstanceScope", () => {
  it("persists the selected instance id", () => {
    render(
      <InstanceScopeProvider>
        <Probe />
      </InstanceScopeProvider>,
    );
    expect(screen.getByText("current:")).toBeTruthy();
    fireEvent.click(screen.getByRole("button"));
    expect(screen.getByText("current:qq-200002")).toBeTruthy();
    expect(localStorage.getItem("bf.instance")).toBe("qq-200002");
  });

  it("restores the id from storage on mount", () => {
    localStorage.setItem("bf.instance", "qq-100001");
    render(
      <InstanceScopeProvider>
        <Probe />
      </InstanceScopeProvider>,
    );
    expect(screen.getByText("current:qq-100001")).toBeTruthy();
  });
});

describe("resolveInstanceId", () => {
  const list = [makeInstance("qq-100001"), makeInstance("qq-200002")];

  it("keeps a preferred id that still exists", () => {
    expect(resolveInstanceId("qq-200002", list)).toBe("qq-200002");
  });

  it("falls back to the first account for an unknown id", () => {
    expect(resolveInstanceId("qq-gone", list)).toBe("qq-100001");
  });

  it("returns empty when the list is empty", () => {
    expect(resolveInstanceId("qq-100001", [])).toBe("");
  });
});
