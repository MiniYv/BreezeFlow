import { createContext, useContext, useMemo, useState, type ReactNode } from "react";

type Toast = { id: number; text: string; tone: "ok" | "bad" };

type ToastApi = {
  show: (text: string, tone?: "ok" | "bad") => void;
};

const ToastContext = createContext<ToastApi | null>(null);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<Toast[]>([]);

  const api = useMemo<ToastApi>(
    () => ({
      show: (text, tone = "ok") => {
        const id = Date.now() + Math.floor(Math.random() * 1000);
        setItems((prev) => [...prev, { id, text, tone }]);
        setTimeout(() => {
          setItems((prev) => prev.filter((item) => item.id !== id));
        }, 2600);
      },
    }),
    [],
  );

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div className="pointer-events-none fixed bottom-6 right-6 z-50 flex flex-col gap-2">
        {items.map((item) => (
          <div
            key={item.id}
            className={`rounded-xl px-4 py-2 text-sm text-white shadow-lg ${
              item.tone === "ok" ? "bg-flow-teal" : "bg-flow-clay"
            }`}
          >
            {item.text}
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastApi {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error("useToast must be used inside ToastProvider");
  return ctx;
}
