import { Link, getRouteApi, useNavigate } from "@tanstack/react-router";
import { Eye, EyeOff, Fingerprint, KeyRound, LoaderCircle, ShieldCheck } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Trans, useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { webContext } from "@/lib/context";
import { usePageTitle } from "@/lib/page-title";
import { type RequestOptionsJSON, externalPageURL, getPasskey, passkeysSupported } from "@/lib/passkey";
import { subUrl } from "@/lib/url";

export interface LoginSource {
  id: number;
  name: string;
  isDefault: boolean;
}

export interface SignInPage {
  loginSources: LoginSource[];
  samlLoginSources?: LoginSource[];
}

interface SignInResponse {
  mfa?: boolean;
}

interface SignInErrorResponse {
  error?: string;
  fields?: Record<string, string | null>;
}

// Field display order. The first key with a server-side error gets focus.
const FIELD_ORDER = ["username", "password"] as const;

// How many times signing in with a passkey is tried in a row before the
// visitor is asked whether to try again or sign in another way.
const MAX_PASSKEY_ATTEMPTS = 3;

// The server lets a passkey challenge expire after a minute.
const DEFAULT_PASSKEY_TIMEOUT_MS = 60_000;

type PasskeyResult = "signed-in" | "failed" | "timed-out" | "cancelled";

type PasskeyState =
  | { status: "waiting"; attempt: number }
  | { status: "stopped"; reason: "attempts" | "timed-out" | "cancelled" };

const route = getRouteApi("/user/sign-in");

function samlErrorMessageKey(code: string | null): string | null {
  switch (code) {
    case "conflict":
      return "auth.saml_account_conflict";
    case "prohibited":
      return "auth.prohibit_login_desc";
    case "invalid_username":
      return "auth.saml_invalid_username";
    case "failed":
      return "auth.saml_sign_in_failed";
    default:
      return null;
  }
}

function samlStartHref(sourceID: number): string {
  const redirectTo = new URLSearchParams(window.location.search).get("redirect_to") ?? "";
  const base = subUrl(`/user/saml/${sourceID}`);
  return redirectTo ? `${base}?redirect_to=${encodeURIComponent(redirectTo)}` : base;
}

// redirectAfterSignIn leaves for the page the visitor was sent to sign in
// from.
function redirectAfterSignIn() {
  const to = new URLSearchParams(window.location.search).get("redirect_to") ?? "";
  // /redirect is a server endpoint (303), must be a full navigation.
  window.location.assign(subUrl("/redirect") + "?to=" + encodeURIComponent(to));
}

// signInWithPasskey asks the browser for a passkey of the site and signs in
// its owner. Stopping the signal cancels the browser prompt.
async function signInWithPasskey(stop: AbortSignal): Promise<PasskeyResult> {
  try {
    const challenge = await fetch(subUrl("/api/web/user/sign-in/passkey/challenge"), {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      signal: stop,
    });
    if (!challenge.ok) return "failed";
    const options = (await challenge.json()) as RequestOptionsJSON;

    // Browsers report a timeout and the visitor cancelling the same way, so
    // the timeout is ours to tell them apart.
    const request = new AbortController();
    let timedOut = false;
    const timer = window.setTimeout(() => {
      timedOut = true;
      request.abort();
    }, options.publicKey.timeout ?? DEFAULT_PASSKEY_TIMEOUT_MS);
    const cancel = () => request.abort();
    stop.addEventListener("abort", cancel);
    let credential;
    try {
      credential = await getPasskey(options, request.signal);
    } catch (err) {
      if (timedOut) return "timed-out";
      if (err instanceof DOMException && err.name === "NotAllowedError") return "cancelled";
      return "failed";
    } finally {
      window.clearTimeout(timer);
      stop.removeEventListener("abort", cancel);
    }

    const res = await fetch(subUrl("/api/web/user/sign-in/passkey"), {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(credential),
      signal: stop,
    });
    return res.ok ? "signed-in" : "failed";
  } catch {
    return "failed";
  }
}

export function SignIn() {
  const { t } = useTranslation();
  usePageTitle(t("sign_in"));
  const navigate = useNavigate();
  const { loginSources, samlLoginSources = [] } = route.useLoaderData();
  const defaultSource = loginSources.find((s) => s.isDefault);
  const initialSAMLErrorKey = samlErrorMessageKey(new URLSearchParams(window.location.search).get("saml_error"));

  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [loginSource, setLoginSource] = useState<number>(defaultSource?.id ?? 0);
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(() =>
    initialSAMLErrorKey ? t(initialSAMLErrorKey) : null,
  );
  const [fieldErrors, setFieldErrors] = useState<Record<string, string | null>>({});
  const usernameRef = useRef<HTMLInputElement>(null);
  const passwordRef = useRef<HTMLInputElement>(null);
  const [passkeyPageURL] = useState(externalPageURL);
  // Visitors sign in with a passkey unless their browser does not support
  // passkeys, passkeys do not work here, a SAML source is the default or just
  // returned an error, or they choose the password.
  const hasDefaultSAML = samlLoginSources.some((s) => s.isDefault);
  const [method, setMethod] = useState<"passkey" | "password">(() =>
    passkeysSupported() && !passkeyPageURL && !initialSAMLErrorKey && !hasDefaultSAML ? "passkey" : "password",
  );
  const [passkey, setPasskey] = useState<PasskeyState>({ status: "waiting", attempt: 1 });
  // Bumped to try signing in with a passkey again.
  const [passkeyRun, setPasskeyRun] = useState(0);

  useEffect(() => {
    if (method !== "passkey") return;
    const stop = new AbortController();
    void (async () => {
      for (let attempt = 1; attempt <= MAX_PASSKEY_ATTEMPTS; attempt++) {
        setPasskey({ status: "waiting", attempt });
        const result = await signInWithPasskey(stop.signal);
        if (stop.signal.aborted) return;
        if (result === "signed-in") {
          redirectAfterSignIn();
          return;
        }
        if (result !== "failed") {
          setPasskey({ status: "stopped", reason: result });
          return;
        }
      }
      setPasskey({ status: "stopped", reason: "attempts" });
    })();
    return () => stop.abort();
  }, [method, passkeyRun]);

  function startPasskey() {
    setFormError(null);
    setFieldErrors({});
    setPasskey({ status: "waiting", attempt: 1 });
    setMethod("passkey");
  }

  function onSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setFormError(null);
    setFieldErrors({});
    setSubmitting(true);
    void (async () => {
      try {
        const res = await fetch(subUrl("/api/web/user/sign-in"), {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ username, password, loginSource }),
        });
        if (!res.ok) {
          const body = (await res.json().catch(() => ({}))) as SignInErrorResponse;
          if (body.error) setFormError(body.error);
          else setFormError(null);
          let focusField: (typeof FIELD_ORDER)[number] | undefined;
          if (body.fields) {
            setFieldErrors(body.fields);
            focusField = FIELD_ORDER.find((f) => f in (body.fields ?? {}));
          }
          if (!body.error && !body.fields) {
            setFormError(t("auth.sign_in_failed"));
          }
          setSubmitting(false);
          // Defer focus past the React commit so the fieldset is re-enabled
          // (.focus() is a no-op while the field is inside a disabled fieldset).
          requestAnimationFrame(() => {
            if (focusField === "username") usernameRef.current?.focus();
            else if (focusField === "password") passwordRef.current?.focus();
          });
          return;
        }
        const data = (await res.json()) as SignInResponse;
        if (data.mfa) {
          // Preserve ?redirect_to= so the MFA step can finalize the same target.
          const search = new URLSearchParams(window.location.search);
          const redirectTo = search.get("redirect_to");
          await navigate({
            to: "/user/mfa",
            search: redirectTo ? { redirect_to: redirectTo } : {},
          });
          return;
        }
        redirectAfterSignIn();
      } catch {
        setFormError(t("auth.sign_in_failed"));
        setSubmitting(false);
      }
    })();
  }

  if (method === "passkey") {
    return (
      <main className="flex flex-1 items-center justify-center px-4 py-10 sm:px-6 sm:py-16">
        <Card className="w-full max-w-md">
          <CardHeader className="items-center text-center">
            <CardTitle>{t("sign_in")}</CardTitle>
          </CardHeader>
          <CardContent className="pt-2">
            <PasskeySignIn
              state={passkey}
              samlSources={samlLoginSources}
              onRetry={() => {
                setPasskey({ status: "waiting", attempt: 1 });
                setPasskeyRun((n) => n + 1);
              }}
              onUsePassword={() => setMethod("password")}
            />
          </CardContent>
        </Card>
      </main>
    );
  }

  return (
    <main className="flex flex-1 items-center justify-center px-4 py-10 sm:px-6 sm:py-16">
      <Card className="w-full max-w-md">
        <CardHeader className="items-center text-center">
          <CardTitle>{t("sign_in")}</CardTitle>
        </CardHeader>
        <CardContent className="pt-2">
          <form onSubmit={onSubmit} noValidate>
            <fieldset disabled={submitting} className="contents">
              {formError && (
                <div
                  role="alert"
                  className="mb-4 rounded-md border border-(--color-destructive) bg-(--color-destructive)/10 px-3 py-2 text-sm text-(--color-destructive)"
                >
                  {formError}
                </div>
              )}

              <div className="flex flex-col gap-4">
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="username">{t("username")}</Label>
                  <Input
                    ref={usernameRef}
                    id="username"
                    name="username"
                    type="text"
                    autoComplete="username"
                    required
                    autoFocus
                    tabIndex={1}
                    placeholder={t("username_placeholder")}
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    aria-invalid={"username" in fieldErrors ? true : undefined}
                    aria-describedby={fieldErrors.username ? "username-error" : undefined}
                  />
                  {fieldErrors.username && (
                    <p id="username-error" className="text-sm text-(--color-destructive)">
                      {fieldErrors.username}
                    </p>
                  )}
                </div>

                <div className="flex flex-col gap-1.5">
                  <div className="flex items-center justify-between gap-3">
                    <Label htmlFor="password">{t("password")}</Label>
                    <Button variant="link" size="inline" asChild>
                      <Link
                        activeOptions={{ exact: true }}
                        to="/user/reset-password"
                        tabIndex={submitting ? -1 : 7}
                        aria-disabled={submitting || undefined}
                        className={submitting ? "pointer-events-none opacity-50" : undefined}
                        onClick={(e) => {
                          if (submitting) e.preventDefault();
                        }}
                      >
                        {t("auth.forget_password")}
                      </Link>
                    </Button>
                  </div>
                  <div className="relative">
                    <Input
                      ref={passwordRef}
                      id="password"
                      name="password"
                      type={showPassword ? "text" : "password"}
                      autoComplete="current-password"
                      required
                      tabIndex={2}
                      placeholder={t("password_placeholder")}
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      aria-invalid={"password" in fieldErrors ? true : undefined}
                      aria-describedby={fieldErrors.password ? "password-error" : undefined}
                      className="pr-10"
                    />
                    <button
                      type="button"
                      tabIndex={3}
                      disabled={submitting}
                      onClick={() => setShowPassword((v) => !v)}
                      aria-label={showPassword ? t("auth.hide_password") : t("auth.show_password")}
                      aria-pressed={showPassword}
                      className="absolute inset-y-0 right-0 flex w-10 cursor-pointer items-center justify-center rounded-r-md text-(--color-muted-foreground) outline-none hover:text-(--color-foreground) focus-visible:text-(--color-foreground) focus-visible:ring-1 focus-visible:ring-(--color-ring) disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      {showPassword ? (
                        <EyeOff className="size-4" aria-hidden />
                      ) : (
                        <Eye className="size-4" aria-hidden />
                      )}
                    </button>
                  </div>
                  {fieldErrors.password && (
                    <p id="password-error" className="text-sm text-(--color-destructive)">
                      {fieldErrors.password}
                    </p>
                  )}
                </div>

                {loginSources.length > 0 && (
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="login_source">{t("auth.auth_source")}</Label>
                    <Select
                      value={String(loginSource)}
                      onValueChange={(v) => setLoginSource(Number(v))}
                      disabled={submitting}
                    >
                      <SelectTrigger id="login_source" tabIndex={4}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="0">{t("auth.local")}</SelectItem>
                        {loginSources.map((s) => (
                          <SelectItem key={s.id} value={String(s.id)}>
                            {s.name}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                )}

                <div className="mt-2 flex flex-col gap-3">
                  <Button type="submit" disabled={submitting} tabIndex={5} className="w-full">
                    {submitting ? t("auth.sign_in_submitting") : t("sign_in")}
                  </Button>
                  {samlLoginSources.map((s) => (
                    <Button key={s.id} variant={s.isDefault ? "default" : "outline"} asChild className="w-full">
                      <a
                        href={samlStartHref(s.id)}
                        aria-disabled={submitting || undefined}
                        className={submitting ? "pointer-events-none opacity-50" : undefined}
                        onClick={(e) => {
                          if (submitting) e.preventDefault();
                        }}
                      >
                        <ShieldCheck className="size-4" aria-hidden />
                        {t("auth.saml_sign_in_with", { name: s.name })}
                      </a>
                    </Button>
                  ))}
                  {passkeysSupported() && passkeyPageURL ? (
                    <p className="text-center text-sm text-(--color-muted-foreground)">
                      <Trans
                        i18nKey="auth.passkey_wrong_host"
                        values={{ externalURL: webContext.externalURL }}
                        components={{
                          url: (
                            <a
                              href={passkeyPageURL}
                              tabIndex={submitting ? -1 : 6}
                              aria-disabled={submitting || undefined}
                              className={`wrap-anywhere text-(--color-primary) underline ${submitting ? "pointer-events-none opacity-50" : ""}`}
                              onClick={(e) => {
                                if (submitting) e.preventDefault();
                              }}
                            />
                          ),
                        }}
                      />{" "}
                      <Button type="button" variant="link" size="inline" tabIndex={6} onClick={startPasskey}>
                        {t("auth.passkey_use_anyway")}
                      </Button>
                    </p>
                  ) : passkeysSupported() ? (
                    <Button type="button" variant="outline" tabIndex={6} className="w-full" onClick={startPasskey}>
                      <KeyRound className="size-4" aria-hidden />
                      {t("auth.passkey_sign_in")}
                    </Button>
                  ) : null}
                  <Button variant="link" size="inline" asChild className="self-center">
                    <Link
                      activeOptions={{ exact: true }}
                      to="/user/sign-up"
                      tabIndex={submitting ? -1 : 8}
                      aria-disabled={submitting || undefined}
                      className={submitting ? "pointer-events-none opacity-50" : undefined}
                      onClick={(e) => {
                        if (submitting) e.preventDefault();
                      }}
                    >
                      {t("auth.sign_up_now")}
                    </Link>
                  </Button>
                </div>
              </div>
            </fieldset>
          </form>
        </CardContent>
      </Card>
    </main>
  );
}

// PasskeySignIn shows the sign-in with a passkey in progress, and once it
// stopped, offers to try again or to sign in with the password.
function PasskeySignIn({
  state,
  samlSources,
  onRetry,
  onUsePassword,
}: {
  state: PasskeyState;
  samlSources: LoginSource[];
  onRetry: () => void;
  onUsePassword: () => void;
}) {
  const { t } = useTranslation();
  const retryRef = useRef<HTMLButtonElement>(null);
  const stopped = state.status === "stopped";

  // Move focus to the options once they replace the progress, so keyboard
  // and screen reader users land on them.
  useEffect(() => {
    if (stopped) retryRef.current?.focus();
  }, [stopped]);

  let problem: string | null = null;
  if (state.status === "stopped" && state.reason === "attempts") {
    problem = t("auth.passkey_failed_attempts", { max: MAX_PASSKEY_ATTEMPTS });
  } else if (state.status === "stopped" && state.reason === "timed-out") {
    problem = t("auth.passkey_timed_out");
  }

  return (
    <div className="flex flex-col items-center gap-4 text-center">
      <span className="rounded-full bg-(--color-surface) p-3">
        <Fingerprint className="size-8" aria-hidden />
      </span>
      <div className="flex flex-col gap-1">
        <h2 className="font-semibold">{t("auth.passkey_sign_in")}</h2>
        <p className="text-sm text-(--color-muted-foreground)">{t("auth.passkey_sign_in_desc")}</p>
      </div>

      {state.status === "waiting" ? (
        <p role="status" className="flex items-center gap-2 text-sm">
          <LoaderCircle className="size-4 shrink-0 motion-safe:animate-spin" aria-hidden />
          {state.attempt === 1
            ? t("auth.passkey_waiting")
            : t("auth.passkey_retrying", { attempt: state.attempt, max: MAX_PASSKEY_ATTEMPTS })}
        </p>
      ) : problem ? (
        <div
          role="alert"
          className="w-full rounded-md border border-(--color-destructive) bg-(--color-destructive)/10 px-3 py-2 text-sm text-(--color-destructive)"
        >
          {problem}
        </div>
      ) : null}

      <div className="mt-2 flex w-full flex-col gap-3">
        {stopped ? (
          <>
            <Button ref={retryRef} type="button" className="w-full" onClick={onRetry}>
              <KeyRound className="size-4" aria-hidden />
              {t("auth.passkey_try_again")}
            </Button>
            <Button type="button" variant="outline" className="w-full" onClick={onUsePassword}>
              {t("auth.passkey_use_password")}
            </Button>
          </>
        ) : (
          <Button type="button" variant="link" size="inline" className="self-center" onClick={onUsePassword}>
            {t("auth.passkey_use_password")}
          </Button>
        )}
        {samlSources.map((s) => (
          <Button key={s.id} variant="outline" asChild className="w-full">
            <a href={samlStartHref(s.id)}>
              <ShieldCheck className="size-4" aria-hidden />
              {t("auth.saml_sign_in_with", { name: s.name })}
            </a>
          </Button>
        ))}
        <Button variant="link" size="inline" asChild className="self-center">
          <Link activeOptions={{ exact: true }} to="/user/sign-up">
            {t("auth.sign_up_now")}
          </Link>
        </Button>
      </div>
    </div>
  );
}
