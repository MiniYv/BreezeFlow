import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { LogIn } from "lucide-react";
import { api, ApiError } from "@/api/client";
import { useLocale } from "@/i18n";
import { Button } from "@/components/ui/Button";

export default function Login() {
  const { t } = useLocale();
  const navigate = useNavigate();
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    void api
      .state()
      .then(() => navigate("/", { replace: true }))
      .catch(() => undefined);
  }, [navigate]);

  const submit = async () => {
    if (!token.trim()) {
      setError(t("login.errors.empty"));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await api.login(token.trim());
      void api.state().then(() => navigate("/", { replace: true }));
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) setError(t("login.errors.invalid"));
      else setError(t("login.errors.network"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center px-6">
      <div className="w-full max-w-md rounded-3xl bg-white/85 p-9 shadow-2xl shadow-black/8 backdrop-blur">
        <div className="mb-8 flex items-center gap-3">
          <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-flow-teal/12">
            <LogIn className="h-5 w-5 text-flow-teal" />
          </span>
          <div>
            <h1 className="text-xl font-semibold text-flow-ink">{t("login.title")}</h1>
            <p className="text-xs text-flow-mute">{t("login.subtitle")}</p>
          </div>
        </div>

        <label className="mb-2 block text-sm font-medium text-flow-ink" htmlFor="token">
          {t("login.tokenLabel")}
        </label>
        <input
          id="token"
          value={token}
          onChange={(event) => setToken(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Enter") void submit();
          }}
          placeholder={t("login.tokenPlaceholder")}
          className="mb-2 w-full rounded-xl border border-black/10 bg-white px-4 py-3 font-mono text-sm outline-none focus:border-flow-teal"
        />
        <p className="mb-5 text-xs text-flow-mute">{t("login.hint")}</p>

        {error ? <p className="mb-4 text-sm text-flow-clay">{error}</p> : null}

        <Button full size="lg" onClick={() => void submit()} disabled={busy}>
          {busy ? t("login.submitting") : t("login.submit")}
        </Button>
      </div>
    </div>
  );
}
