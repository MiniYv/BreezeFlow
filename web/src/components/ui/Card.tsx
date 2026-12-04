import { type ReactNode } from "react";

type Props = {
  children: ReactNode;
  className?: string;
  padded?: boolean;
};

// Shared surface: rounded, soft shadow, no colour baked in.
export function Card({ children, className = "", padded = true }: Props) {
  return (
    <section
      className={`rounded-2xl bg-white/85 shadow-xl shadow-black/5 backdrop-blur-sm flow-lift hover:-translate-y-1 hover:shadow-2xl hover:shadow-black/10 active:scale-[0.99] active:translate-y-0 ${
        padded ? "p-6" : ""
      } ${className}`}
    >
      {children}
    </section>
  );
}

export function CardTitle({ title, hint }: { title: string; hint?: string }) {
  return (
    <header className="mb-4">
      <h2 className="text-base font-semibold text-flow-ink">{title}</h2>
      {hint ? <p className="mt-1 text-xs text-flow-mute">{hint}</p> : null}
    </header>
  );
}
