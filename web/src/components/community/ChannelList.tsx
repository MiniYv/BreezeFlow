import { Lock } from "lucide-react";
import { useLocale } from "@/i18n";
import type { Channel } from "@/api/communityTypes";

type Props = {
  channels: Channel[];
  activeId: string;
  onSelect: (id: string) => void;
};

export function ChannelList({ channels, activeId, onSelect }: Props) {
  const { t } = useLocale();
  return (
    <div className="rounded-2xl border border-black/5 bg-white/85 p-3 shadow-sm">
      <p className="mb-2 px-2 text-xs font-medium uppercase tracking-wide text-flow-mute">
        {t("community.channels.title")}
      </p>
      {channels.length === 0 ? (
        <p className="px-2 py-2 text-xs text-flow-mute">{t("community.channels.empty")}</p>
      ) : (
        <ul className="flex gap-2 overflow-x-auto lg:flex-col lg:overflow-visible" data-testid="channel-list">
          {channels.map((channel) => {
            const active = channel.id === activeId;
            return (
              <li key={channel.id} className="shrink-0 lg:shrink">
                <button
                  type="button"
                  data-testid={`channel-${channel.id}`}
                  aria-pressed={active}
                  onClick={() => onSelect(channel.id)}
                  className={`flex w-full min-w-[150px] flex-col items-start gap-0.5 rounded-xl px-3 py-2 text-left transition-colors ${
                    active ? "bg-flow-teal/12 text-flow-teal" : "text-flow-ink/80 hover:bg-black/5"
                  }`}
                >
                  <span className="flex w-full items-center gap-1.5 text-sm font-medium">
                    <span className="truncate">{channel.name}</span>
                    {!channel.postingEnabled ? (
                      <span title={t("community.channels.readonly")} aria-label={t("community.channels.readonly")}>
                        <Lock className="h-3 w-3 shrink-0" />
                      </span>
                    ) : null}
                  </span>
                  <span className="font-mono text-[10px] text-flow-mute">{channel.id}</span>
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
