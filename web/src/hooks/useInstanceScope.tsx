import { createContext, useContext, useState, type ReactNode } from "react";
import type { InstanceView } from "@/api/types";

const STORAGE_KEY = "bf.instance";

type InstanceScopeValue = {
  instanceId: string;
  setInstanceId: (id: string) => void;
};

const InstanceScopeContext = createContext<InstanceScopeValue | null>(null);

// One panel manages many QQ accounts; scoped pages share the current account
// id so actions/logs target the same instance the user is looking at.
export function InstanceScopeProvider({ children }: { children: ReactNode }) {
  const [instanceId, setInstanceIdState] = useState<string>(
    () => localStorage.getItem(STORAGE_KEY) ?? "",
  );

  const setInstanceId = (id: string) => {
    localStorage.setItem(STORAGE_KEY, id);
    setInstanceIdState(id);
  };

  return (
    <InstanceScopeContext.Provider value={{ instanceId, setInstanceId }}>
      {children}
    </InstanceScopeContext.Provider>
  );
}

export function useInstanceScope(): InstanceScopeValue {
  const ctx = useContext(InstanceScopeContext);
  if (!ctx) throw new Error("useInstanceScope must be used inside InstanceScopeProvider");
  return ctx;
}

// Resolve the preferred id against the live list, falling back to the first
// account so a removed instance never leaves a page pointing at a dead id.
export function resolveInstanceId(preferred: string, instances: InstanceView[]): string {
  if (preferred && instances.some((i) => i.id === preferred)) return preferred;
  return instances[0]?.id ?? "";
}
