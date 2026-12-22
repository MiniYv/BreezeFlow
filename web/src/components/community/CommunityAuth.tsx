import { useState } from "react";
import { LogIn, UserPlus } from "lucide-react";
import { communityApi } from "@/api/community";
import { Button } from "@/components/ui/Button";
import { Card } from "@/components/ui/Card";
import { useLocale } from "@/i18n";
import type { CommunitySession } from "@/lib/communityCache";

type Props = {
  onSession: (session: CommunitySession) => void;
};

type Mode = "login" | "register";

const INPUT_CLASS =
  "w-full rounded-xl border border-black/10 bg-white px-3 py-2 text-sm text-flow-ink outline-none focus:border-flow-teal focus:ring-2 focus:ring-flow-teal/20";

export function CommunityAuth({ onSession }: Props) {
  const { t } = useLocale();
  const [mode, setMode] = useState<Mode>("login");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [nickname, setNickname] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const fail = (err: unknown) => {
    setError(err instanceof Error && err.message ? err.message : t("community.errors.generic"));
  };

  const submit = async () => {
    setError("");
    const trimmedUser = username.trim();
    if (mode === "login") {
      if (!trimmedUser || !password) {
        setError(t("community.auth.required"));
        return;
      }
      setBusy(true);
      try {
        const res = await communityApi.login({ username: trimmedUser, password });
        onSession({ token: res.token, user: res.user });
      } catch (err) {
        fail(err);
      } finally {
        setBusy(false);
      }
      return;
    }
    if (trimmedUser.length < 3 || trimmedUser.length > 32) {
      setError(t("community.auth.usernameRule"));
      return;
    }
    if (password.length < 8 || password.length > 72) {
      setError(t("community.auth.passwordRule"));
      return;
    }
    const trimmedNick = nickname.trim();
    if (trimmedNick.length < 1 || trimmedNick.length > 32) {
      setError(t("community.auth.nicknameRule"));
      return;
    }
    setBusy(true);
    try {
      const res = await communityApi.register({ username: trimmedUser, password, nickname: trimmedNick });
      onSession({ token: res.token, user: res.user });
    } catch (err) {
      fail(err);
    } finally {
      setBusy(false);
    }
  };

  const continueAsGuest = async () => {
    setError("");
    setBusy(true);
    try {
      const res = await communityApi.guest();
      onSession({ token: res.token, user: res.user });
    } catch (err) {
      fail(err);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="mx-auto grid max-w-4xl gap-6 lg:grid-cols-2">
      <Card>
        <h2 className="text-xl font-semibold text-flow-ink">{t("community.auth.welcomeTitle")}</h2>
        <p className="mt-2 text-sm leading-relaxed text-flow-mute">{t("community.auth.welcomeText")}</p>
        <div className="mt-6 rounded-xl bg-flow-teal/8 p-4 text-sm text-flow-ink">
          <p className="font-medium">{t("community.auth.guest")}</p>
          <p className="mt-1 text-xs leading-relaxed text-flow-mute">{t("community.auth.guestHint")}</p>
          <Button variant="subtle" size="sm" disabled={busy} onClick={() => void continueAsGuest()} testId="auth-guest">
            {t("community.auth.guest")}
          </Button>
        </div>
      </Card>
      <Card>
        <div className="mb-4 flex gap-2" role="tablist">
          {(["login", "register"] as Mode[]).map((item) => (
            <button
              key={item}
              type="button"
              role="tab"
              aria-selected={mode === item}
              data-testid={`auth-tab-${item}`}
              onClick={() => {
                setMode(item);
                setError("");
              }}
              className={`rounded-xl px-4 py-2 text-sm font-medium transition-colors ${
                mode === item ? "bg-flow-teal text-white" : "bg-black/[0.03] text-flow-ink/75 hover:bg-black/[0.06]"
              }`}
            >
              {item === "login" ? t("community.auth.loginTab") : t("community.auth.registerTab")}
            </button>
          ))}
        </div>
        <div className="space-y-4">
          <div>
            <label htmlFor="community-auth-username" className="mb-1 block text-xs text-flow-mute">
              {t("community.auth.username")}
            </label>
            <input
              id="community-auth-username"
              data-testid="auth-username"
              className={INPUT_CLASS}
              autoComplete="username"
              value={username}
              onChange={(event) => setUsername(event.target.value)}
            />
          </div>
          <div>
            <label htmlFor="community-auth-password" className="mb-1 block text-xs text-flow-mute">
              {t("community.auth.password")}
            </label>
            <input
              id="community-auth-password"
              data-testid="auth-password"
              type="password"
              className={INPUT_CLASS}
              autoComplete={mode === "login" ? "current-password" : "new-password"}
              value={password}
              onChange={(event) => setPassword(event.target.value)}
            />
          </div>
          {mode === "register" ? (
            <div>
              <label htmlFor="community-auth-nickname" className="mb-1 block text-xs text-flow-mute">
                {t("community.auth.nickname")}
              </label>
              <input
                id="community-auth-nickname"
                data-testid="auth-nickname"
                className={INPUT_CLASS}
                value={nickname}
                onChange={(event) => setNickname(event.target.value)}
              />
            </div>
          ) : null}
          {error ? (
            <p role="alert" data-testid="auth-error" className="rounded-xl bg-red-50 px-3 py-2 text-xs text-red-700">
              {error}
            </p>
          ) : null}
          <Button full disabled={busy} testId="auth-submit" onClick={() => void submit()}>
            {mode === "login" ? <LogIn className="h-4 w-4" /> : <UserPlus className="h-4 w-4" />}
            {busy
              ? t("community.auth.working")
              : mode === "login"
                ? t("community.auth.login")
                : t("community.auth.register")}
          </Button>
        </div>
      </Card>
    </div>
  );
}
