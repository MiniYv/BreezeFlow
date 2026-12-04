import { Link } from "react-router-dom";
import { Compass } from "lucide-react";
import { useLocale } from "@/i18n";

export default function NotFound() {
  const { t } = useLocale();

  return (
    <div className="flex min-h-full flex-col items-center justify-center px-6 text-center">
      <div className="relative mb-8">
        <span className="select-none text-[9rem] font-bold leading-none tracking-tighter text-flow-teal/12">
          {t("notFound.code")}
        </span>
        <Compass
          className="absolute left-1/2 top-1/2 h-16 w-16 -translate-x-1/2 -translate-y-1/2 text-flow-teal animate-[spin_18s_linear_infinite]"
          aria-hidden
        />
      </div>

      <h1 className="mb-2 text-2xl font-semibold text-flow-ink">{t("notFound.title")}</h1>
      <p className="mb-2 text-sm text-flow-mute">{t("notFound.subtitle")}</p>
      <p className="mb-7 text-xs text-flow-mute">{t("notFound.hint")}</p>

      <Link
        to="/"
        className="rounded-xl bg-flow-teal px-6 py-3 text-sm font-medium text-white shadow-lg shadow-flow-teal/20 transition-colors hover:bg-[#3f8a87]"
      >
        {t("notFound.home")}
      </Link>
    </div>
  );
}
