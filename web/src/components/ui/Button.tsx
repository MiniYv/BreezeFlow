import type { ReactNode } from "react";

type Variant = "primary" | "ghost" | "danger" | "subtle";
type Size = "sm" | "md" | "lg";

const variants: Record<Variant, string> = {
  primary: "bg-flow-teal text-white hover:bg-[#3f8a87] shadow-lg shadow-flow-teal/20",
  ghost: "bg-white text-flow-ink hover:bg-black/5 border border-black/10",
  danger: "bg-flow-clay text-white hover:bg-[#a9665a]",
  subtle: "bg-flow-teal/10 text-flow-teal hover:bg-flow-teal/15",
};

const sizes: Record<Size, string> = {
  sm: "px-3 py-1.5 text-xs",
  md: "px-4 py-2 text-sm",
  lg: "px-6 py-3 text-base",
};

type Props = {
  children: ReactNode;
  onClick?: () => void;
  variant?: Variant;
  size?: Size;
  disabled?: boolean;
  full?: boolean;
  type?: "button" | "submit";
  testId?: string;
};

export function Button({
  children,
  onClick,
  variant = "primary",
  size = "md",
  disabled = false,
  full = false,
  type = "button",
  testId,
}: Props) {
  return (
    <button
      type={type}
      onClick={onClick}
      disabled={disabled}
      data-testid={testId}
      className={`inline-flex items-center justify-center gap-2 rounded-xl font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
        variants[variant]
      } ${sizes[size]} ${full ? "w-full" : ""}`}
    >
      {children}
    </button>
  );
}
