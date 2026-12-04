import { useEffect, useState, type ReactNode } from "react";
import { Menu } from "lucide-react";
import { Sidebar } from "./Sidebar";
import { useLocale } from "@/i18n";

export function AppShell({ children }: { children: ReactNode }) {
  const [menuOpen, setMenuOpen] = useState(false);
  const { messages } = useLocale();

  useEffect(() => {
    if (!menuOpen) return;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape") setMenuOpen(false);
    };
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    window.addEventListener("keydown", closeOnEscape);
    return () => {
      document.body.style.overflow = previousOverflow;
      window.removeEventListener("keydown", closeOnEscape);
    };
  }, [menuOpen]);

  return (
    <div className="flex min-h-screen">
      <Sidebar />
      <div className="min-w-0 flex-1">
        <header className="mobile-appbar">
          <button
            type="button"
            className="mobile-menu-button"
            aria-label={messages.common.openMenu}
            aria-expanded={menuOpen}
            aria-controls="mobile-navigation"
            onClick={() => setMenuOpen(true)}
          >
            <Menu aria-hidden="true" />
          </button>
          <span className="mobile-appbar-title">{messages.common.appName}</span>
        </header>
        <main className="min-w-0 px-4 py-5 sm:px-6 sm:py-8 lg:px-10">{children}</main>
      </div>
      {menuOpen ? (
        <>
          <button
            className="mobile-drawer-backdrop"
            aria-label={messages.common.closeMenu}
            onClick={() => setMenuOpen(false)}
          />
          <Sidebar mobile open onClose={() => setMenuOpen(false)} />
        </>
      ) : null}
    </div>
  );
}

export function PageHeader({ title, subtitle, action }: { title: string; subtitle?: string; action?: ReactNode }) {
  return (
    <header className="mb-7 flex items-start justify-between gap-4">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight text-flow-ink">{title}</h1>
        {subtitle ? <p className="mt-1 text-sm text-flow-mute">{subtitle}</p> : null}
      </div>
      {action ? <div className="shrink-0">{action}</div> : null}
    </header>
  );
}
