import type { ReactNode } from "react";

type Tone = "ok" | "warn" | "bad" | "info" | "mute";

const tones: Record<Tone, string> = {
  ok: "bg-flow-teal/12 text-flow-teal",
  warn: "bg-flow-amber/15 text-[#a97b24]",
  bad: "bg-flow-clay/15 text-flow-clay",
  info: "bg-flow-sage/15 text-flow-sage",
  mute: "bg-black/5 text-flow-mute",
};

export function Badge({ children, tone = "mute" }: { children: ReactNode; tone?: Tone }) {
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-medium ${tones[tone]}`}
    >
      {children}
    </span>
  );
}

export function Dot({ tone = "mute" }: { tone?: Tone }) {
  const colors: Record<Tone, string> = {
    ok: "bg-flow-teal",
    warn: "bg-flow-amber",
    bad: "bg-flow-clay",
    info: "bg-flow-sage",
    mute: "bg-flow-mute",
  };
  return <span className={`inline-block h-2 w-2 rounded-full ${colors[tone]}`} />;
}
