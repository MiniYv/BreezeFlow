import { useCallback, useEffect, useState } from "react";
import { LogOut } from "lucide-react";
import { useNavigate } from "react-router-dom";
import { AppShell, PageHeader } from "@/components/layout/AppShell";
import { Card, CardTitle } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/components/ui/Toast";
import { api } from "@/api/client";
import { useLocale } from "@/i18n";
import { generateStrongToken } from "@/lib/token";
import { usePolling } from "@/hooks/usePolling";
import type { Locale } from "@/i18n";
import type { StateView } from "@/api/types";

const LEVELS = ["debug", "info", "warn", "error"];


function clearLocalIdentity(): void {
  try {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith("bf.community.") || key === "bf.tickets.index") localStorage.removeItem(key);
    }
  } catch {
    // storage is best-effort only
  }
}

export default function Settings() {
  const { t, messages, locale, setLocale } = useLocale();
  const toast = useToast();
  const navigate = useNavigate();
  const [level, setLevel] = useState<string | null>(null);
  const [token, setToken] = useState<{ permanent: boolean; preview: string } | null>(null);
  const [permanentOn, setPermanentOn] = useState(false);
  const [draft, setDraft] = useState("");
  const [confirmDraft, setConfirmDraft] = useState("");
  const [tokenBusy, setTokenBusy] = useState(false);
  const [mcpEnabled, setMcpEnabled] = useState<boolean | null>(null);
  const [mcpBusy, setMcpBusy] = useState(false);
  const [mcpToken, setMcpToken] = useState<{ configured: boolean; preview: string } | null>(null);
  const [mcpTokenDraft, setMcpTokenDraft] = useState("");
  const [mcpTokenBusy, setMcpTokenBusy] = useState(false);

  const loadToken = useCallback(async () => {
    try {
      const next = await api.token();
      setToken(next);
      setPermanentOn(next.permanent);
    } catch {
      setToken(null);
    }
  }, []);

  useEffect(() => {
    void loadToken();
    void api.mcp().then((next) => setMcpEnabled(next.enabled)).catch(() => setMcpEnabled(null));
    void api.mcpToken().then(setMcpToken).catch(() => setMcpToken(null));
  }, [loadToken]);

  const mismatch = draft !== confirmDraft;
  const canSavePermanent = draft.length > 0 && !mismatch;

  const saveToken = async () => {
    // Turning the switch off means "use a temporary secret from now on"; only an
    // explicit on asks for a new permanent one, so nothing is written by accident.
    const value = permanentOn ? draft : "";
    if (permanentOn && !canSavePermanent) {
      toast.show(mismatch ? t("settings.token.mismatch") : t("settings.token.empty"), "bad");
      return;
    }
    setTokenBusy(true);
    try {
      const next = await api.setToken(value);
      setToken(next);
      setPermanentOn(next.permanent);
      setDraft("");
      setConfirmDraft("");
      toast.show(permanentOn ? t("settings.token.saved") : t("settings.token.savedTemporary"));
    } catch (err) {
      toast.show(String(err), "bad");
    } finally {
      setTokenBusy(false);
    }
  };

  const load = useCallback(() => api.state(), []);
  const poll = usePolling<StateView>(load, 5000);
  const state = poll.data;

  const setMCPService = async (enabled: boolean) => {
    setMcpBusy(true);
    try {
      const next = await api.setMCP(enabled);
      setMcpEnabled(next.enabled);
      toast.show(next.enabled ? t("settings.mcp.started") : t("settings.mcp.stopped"));
    } catch (err) {
      toast.show(String(err), "bad");
    } finally {
      setMcpBusy(false);
    }
  };

  const saveMCPToken = async () => {
    setMcpTokenBusy(true);
    try {
      const next = await api.setMCPToken(mcpTokenDraft);
      setMcpToken(next);
      setMcpTokenDraft("");
      toast.show(t("settings.mcp.tokenSaved"));
    } catch (err) {
      toast.show(String(err), "bad");
    } finally {
      setMcpTokenBusy(false);
    }
  };

  const changeLevel = async (next: string) => {
    try {
      await api.setLogLevel(next);
      setLevel(next);
      toast.show(t("settings.saved"));
    } catch (err) {
      toast.show(String(err), "bad");
    }
  };

  const logout = async () => {
    try {
      await api.logout();
    } finally {
      clearLocalIdentity();
      navigate("/login", { replace: true });
    }
  };

  return (
    <AppShell>
      <PageHeader title={t("settings.title")} subtitle={t("settings.subtitle")} />

      <div className="settings-grid">
        <Card className="settings-compact-card">
          <CardTitle title={t("settings.language")} />
          <div className="flex flex-col gap-2">
            {(["zh-CN", "en-US", "ja-JP"] as Locale[]).map((code) => (
              <button
                key={code}
                onClick={() => setLocale(code)}
                className={`flex items-center justify-between rounded-xl px-4 py-2.5 text-sm transition-colors ${
                  locale === code
                    ? "bg-flow-teal/12 font-medium text-flow-teal"
                    : "bg-black/[0.02] text-flow-ink/75 hover:bg-black/[0.04]"
                }`}
              >
                {messages.common.locale[code]}
                {locale === code ? <span className="text-xs">OK</span> : null}
              </button>
            ))}
          </div>
        </Card>

        <Card className="settings-log-card">
          <CardTitle title={t("settings.logLevel")} hint={t("settings.logLevelHint")} />
          <div className="mb-6 flex flex-wrap gap-2">
            {LEVELS.map((item) => {
              const active = (level ?? state?.logLevel) === item;
              return (
                <button
                  key={item}
                  onClick={() => void changeLevel(item)}
                  className={`rounded-xl px-4 py-2 text-sm transition-colors ${
                    active
                      ? "bg-flow-teal text-white"
                      : "bg-black/[0.02] text-flow-ink/75 hover:bg-black/[0.04]"
                  }`}
                >
                  {messages.common.level[item as keyof typeof messages.common.level]}
                </button>
              );
            })}
          </div>

          <dl className="grid grid-cols-2 gap-3 text-sm">
            <div className="rounded-xl bg-black/[0.02] px-3 py-2">
              <dt className="text-xs text-flow-mute">{t("settings.version")}</dt>
              <dd className="font-medium">{state?.version ?? "-"}</dd>
            </div>
            <div className="rounded-xl bg-black/[0.02] px-3 py-2">
              <dt className="text-xs text-flow-mute">{t("settings.uptime")}</dt>
              <dd className="font-medium">{state?.uptimeSec ?? 0}s</dd>
            </div>
          </dl>
        </Card>

        <Card className="settings-mcp-card">
          <div className="flex items-start justify-between gap-4">
            <CardTitle title={t("settings.mcp.title")} hint={t("settings.mcp.hint")} />
            <button
              type="button"
              role="switch"
              aria-checked={mcpEnabled ?? false}
              aria-label={t("settings.mcp.title")}
              disabled={mcpEnabled === null || mcpBusy}
              onClick={() => void setMCPService(!mcpEnabled)}
              className={`relative inline-flex h-7 w-12 shrink-0 items-center rounded-full transition-colors disabled:cursor-wait disabled:opacity-50 ${mcpEnabled ? "bg-flow-teal" : "bg-black/15"}`}
            >
              <span className={`inline-block h-5 w-5 rounded-full bg-white shadow transition-transform ${mcpEnabled ? "translate-x-6" : "translate-x-1"}`} />
            </button>
          </div>
          <div className="mt-4 flex items-center justify-between gap-4">
            <div>
              <p className="text-sm font-medium">{t(mcpEnabled ? "settings.mcp.running" : "settings.mcp.offline")}</p>
              <p className="mt-1 break-all text-xs text-flow-mute">POST /mcp</p>
            </div>
          </div>
          <div className="mt-5 border-t border-black/5 pt-4">
            <div className="mb-2 flex items-center justify-between gap-3">
              <div>
                <p className="text-sm font-medium">{t("settings.mcp.tokenTitle")}</p>
                <p className="mt-1 text-xs text-flow-mute">{t("settings.mcp.tokenHint")}</p>
              </div>
              <span className="font-mono text-xs text-flow-mute">{mcpToken?.preview || t("settings.mcp.tokenFallback")}</span>
            </div>
            <div className="flex flex-wrap gap-2">
              <input
                type="password"
                value={mcpTokenDraft}
                onChange={(event) => setMcpTokenDraft(event.target.value)}
                placeholder={t("settings.mcp.tokenPlaceholder")}
                className="min-w-[180px] flex-1 rounded-lg border border-black/10 bg-white px-3 py-2 text-sm outline-none focus:border-flow-teal"
              />
              <Button
                variant="ghost"
                onClick={() => setMcpTokenDraft(generateStrongToken())}
                disabled={mcpTokenBusy}
                data-testid="mcp-token-generate"
              >
                {t("common.generateToken")}
              </Button>
              <Button onClick={() => void saveMCPToken()} disabled={mcpTokenBusy || !mcpTokenDraft}>
                {mcpTokenBusy ? t("common.loading") : t("common.save")}
              </Button>
              {mcpToken?.configured ? (
                <Button variant="ghost" onClick={() => void api.setMCPToken("").then(setMcpToken)} disabled={mcpTokenBusy}>
                  {t("settings.mcp.tokenClear")}
                </Button>
              ) : null}
            </div>
          </div>
        </Card>

        <Card className="settings-wide-card">
          <CardTitle title={t("settings.token.title")} hint={t("settings.token.hint")} />
        <div className="mb-4 flex items-center gap-3">
          <button
            type="button"
            onClick={() => setPermanentOn(!permanentOn)}
            className={`relative inline-flex h-6 w-11 items-center rounded-full transition-colors ${
              permanentOn ? "bg-flow-teal" : "bg-black/15"
            }`}
            aria-pressed={permanentOn}
          >
            <span
              className={`inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform ${
                permanentOn ? "translate-x-6" : "translate-x-1"
              }`}
            />
          </button>
          <span className="text-sm font-medium">{t("settings.token.permanent")}</span>
          <span className="font-mono text-xs text-flow-mute">{token?.preview ?? "-"}</span>
          {permanentOn ? null : (
            <span className="text-xs text-flow-amber">{t("settings.token.offHint")}</span>
          )}
        </div>

        <p className="mb-3 text-xs text-flow-mute">{t("settings.token.rule")}</p>
        <div className={`flex flex-wrap items-center gap-2 ${permanentOn ? "" : "opacity-40"}`}>
          <input
            type="password"
            value={draft}
            onChange={(event) => setDraft(event.target.value)}
            disabled={!permanentOn}
            placeholder={t("settings.token.placeholder")}
            className="min-w-[220px] flex-1 rounded-lg border border-black/10 bg-white px-3 py-2 font-mono text-sm outline-none focus:border-flow-teal disabled:cursor-not-allowed disabled:bg-black/[0.03]"
          />
          <input
            type="password"
            value={confirmDraft}
            onChange={(event) => setConfirmDraft(event.target.value)}
            disabled={!permanentOn}
            placeholder={t("settings.token.confirmPlaceholder")}
            className="min-w-[220px] flex-1 rounded-lg border border-black/10 bg-white px-3 py-2 font-mono text-sm outline-none focus:border-flow-teal disabled:cursor-not-allowed disabled:bg-black/[0.03]"
          />
        </div>
        {permanentOn && mismatch ? (
          <p className="mt-2 text-xs text-flow-clay">{t("settings.token.mismatch")}</p>
        ) : null}
        <div className="mt-4">
          <Button
            onClick={() => void saveToken()}
            disabled={tokenBusy || (permanentOn && !canSavePermanent)}
          >
            {tokenBusy ? t("common.loading") : t("common.save")}
          </Button>
        </div>

        </Card>

        <Card className="settings-about-card">
          <CardTitle title={t("settings.about")} hint={t("settings.aboutText")} />
          <Button variant="ghost" onClick={() => void logout()}>
            <LogOut className="h-4 w-4" />
            {t("settings.logout")}
          </Button>
        </Card>
      </div>
    </AppShell>
  );
}
