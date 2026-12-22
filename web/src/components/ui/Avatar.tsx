/* Default avatar shown before an identity is known. */
const PENGUIN =
  "data:image/svg+xml;utf8," +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">` +
      `<circle cx="50" cy="50" r="50" fill="#e8eef0"/>` +
      `<ellipse cx="50" cy="58" rx="26" ry="30" fill="#2f3437"/>` +
      `<circle cx="40" cy="44" r="4.5" fill="#fff"/>` +
      `<circle cx="60" cy="44" r="4.5" fill="#fff"/>` +
      `<circle cx="41.5" cy="45" r="2" fill="#2f3437"/>` +
      `<circle cx="58.5" cy="45" r="2" fill="#2f3437"/>` +
      `<path d="M43 52 Q50 58 57 52 Q53 60 50 60 Q47 60 43 52 Z" fill="#e8b86d"/>` +
      `<ellipse cx="50" cy="88" rx="14" ry="6" fill="#e8b86d"/></svg>`,
  );

import { useEffect, useState } from "react";

// Avatar URLs rotate on the same five-minute cadence as the server-side cache;
// the changing query plus server no-store headers make new bytes appear without
// a manual refresh button or manual browser-cache clearing.
export const AVATAR_REFRESH_MS = 5 * 60 * 1000;

type Props = {
  uin: number;
  size?: number;
  className?: string;
  // Server-side cache version; a new value means new bytes and a new URL, so the
  // browser never shows its stale copy before the fresh one arrives.
  version?: number;
};

function avatarSlot(): number {
  return Math.floor(Date.now() / AVATAR_REFRESH_MS);
}

// Round identity picture; falls back to the penguin until a uin is known.
export function Avatar({ uin, size = 72, className = "", version = 0 }: Props) {
  const [slot, setSlot] = useState(avatarSlot);
  useEffect(() => {
    const id = window.setInterval(() => setSlot(avatarSlot()), AVATAR_REFRESH_MS);
    return () => window.clearInterval(id);
  }, []);
  const query = uin > 0 ? `?v=${version || 0}-${slot}` : "";
  const src = uin > 0 ? `/api/qq/avatar/${uin}${query}` : PENGUIN;
  return (
    <img
      src={src}
      alt={`avatar ${uin || ""}`}
      width={size}
      height={size}
      className={`rounded-full object-cover ring-2 ring-white shadow-md bg-flow-teal/10 ${className}`}
      onError={(event) => {
        (event.target as HTMLImageElement).src = PENGUIN;
      }}
    />
  );
}
