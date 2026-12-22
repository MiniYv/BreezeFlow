import { useEffect, useState } from "react";
import { isSafeImageUrl } from "@/lib/communityMedia";

type Props = {
  url?: string | null;
  name: string;
  size?: number;
};

function initialOf(name: string): string {
  const trimmed = (name || "").trim();
  if (!trimmed) return "?";
  return Array.from(trimmed)[0]?.toUpperCase() ?? "?";
}

// Community avatar: server image when available, otherwise a deterministic
// initial bubble so people are still recognizable without uploading anything.
export function CommunityAvatar({ url, name, size = 36 }: Props) {
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [url]);
  const src = url && isSafeImageUrl(url) && !failed ? url : "";
  if (!src) {
    return (
      <span
        aria-hidden="true"
        data-testid="community-avatar-fallback"
        style={{ width: size, height: size, fontSize: Math.max(12, Math.round(size * 0.4)) }}
        className="inline-flex shrink-0 items-center justify-center rounded-full bg-flow-teal/15 font-semibold text-flow-teal ring-2 ring-white"
      >
        {initialOf(name)}
      </span>
    );
  }
  return (
    <img
      src={src}
      alt={name}
      width={size}
      height={size}
      onError={() => setFailed(true)}
      style={{ width: size, height: size }}
      className="shrink-0 rounded-full bg-flow-teal/10 object-cover ring-2 ring-white"
    />
  );
}
