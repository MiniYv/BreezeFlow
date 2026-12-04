import { createContext, useContext, useMemo, useState, type ReactNode } from "react";
import zhCN from "./zh-CN";
import enUS from "./en-US";
import jaJP from "./ja-JP";

export type Locale = "zh-CN" | "en-US" | "ja-JP";

export type Messages = typeof zhCN;

const bundles: Record<Locale, Messages> = {
  "zh-CN": zhCN,
  "en-US": enUS,
  "ja-JP": jaJP,
};

const STORAGE_KEY = "bf.locale";
const FALLBACK: Locale = "zh-CN";

function readStored(): Locale {
  const raw = localStorage.getItem(STORAGE_KEY);
  if (raw === "zh-CN" || raw === "en-US" || raw === "ja-JP") return raw;
  const nav = navigator.language.toLowerCase();
  if (nav.startsWith("ja")) return "ja-JP";
  if (nav.startsWith("en")) return "en-US";
  return FALLBACK;
}

// Dot-path lookup: "dashboard.status.online" resolves through the bundle.
function resolve(bundle: Messages, path: string): string {
  const parts = path.split(".");
  let node: unknown = bundle;
  for (const part of parts) {
    if (typeof node !== "object" || node === null) return path;
    node = (node as Record<string, unknown>)[part];
  }
  return typeof node === "string" ? node : path;
}

type LocaleContextValue = {
  locale: Locale;
  setLocale: (next: Locale) => void;
  messages: Messages;
  t: (path: string) => string;
};

const LocaleContext = createContext<LocaleContextValue | null>(null);

export function LocaleProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(readStored);

  const value = useMemo<LocaleContextValue>(() => {
    const messages = bundles[locale];
    return {
      locale,
      messages,
      setLocale: (next: Locale) => {
        localStorage.setItem(STORAGE_KEY, next);
        setLocaleState(next);
      },
      t: (path: string) => resolve(messages, path),
    };
  }, [locale]);

  return <LocaleContext.Provider value={value}>{children}</LocaleContext.Provider>;
}

export function useLocale(): LocaleContextValue {
  const ctx = useContext(LocaleContext);
  if (!ctx) throw new Error("useLocale must be used inside LocaleProvider");
  return ctx;
}

export const locales: Locale[] = ["zh-CN", "en-US", "ja-JP"];
