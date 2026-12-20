import { type ReactNode } from "react";

type Props = {
  children: ReactNode;
  className?: string;
  padded?: boolean;
};

// Shared surface. The lift lives on an absolutely positioned backdrop, so the
// card's hit box never moves: a transform on the card itself makes hover flip
// back and forth under the pointer and buttons become hard to click.
export function Card({ children, className = "", padded = true }: Props) {
  return (
    <section className={`group relative rounded-2xl ${className}`}>
      <div
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 rounded-2xl border border-transparent bg-white/90 shadow-lg shadow-black/5 transition-[transform,box-shadow,border-color] duration-300 [transition-timing-function:cubic-bezier(0.34,1.56,0.64,1)] group-hover:-translate-y-1 group-hover:border-black/10 group-hover:shadow-xl group-hover:shadow-black/10"
      />
      <div className={`relative ${padded ? "p-6" : ""}`}>{children}</div>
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
