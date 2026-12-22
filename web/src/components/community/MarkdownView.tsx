import { renderMarkdown } from "@/lib/markdown";

export function MarkdownView({ source, className = "" }: { source: string; className?: string }) {
  return <div className={`space-y-2 ${className}`}>{renderMarkdown(source || "")}</div>;
}
