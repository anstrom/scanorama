import { useEffect, useId, useState } from "react";
import { KeyRound } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "./button";
import { checkSession, oidcLoginURL, signIn } from "../api/session";
import { authGeneration, canApplySession, useAuth } from "../lib/auth";
import { cn } from "../lib/utils";

/**
 * Sign-in prompt. Mounted once in the root layout: on load it asks the server
 * whether a sign-in is needed, and it opens whenever a request gets 401.
 * With auth disabled on the server it never renders.
 */
export function SignInModal() {
  const { authRequired, oidcLabel } = useAuth();

  useEffect(() => {
    void checkSession();
  }, []);

  if (!authRequired) return null;
  return <SignInForm oidcLabel={oidcLabel} />;
}

function SignInForm({ oidcLabel }: { oidcLabel?: string }) {
  const id = useId();
  const queryClient = useQueryClient();
  const [key, setKey] = useState("");
  const [remember, setRemember] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const trimmed = key.trim();
    if (!trimmed) {
      setError("Enter an API key.");
      return;
    }
    setError(null);
    setPending(true);
    const result = await signIn(trimmed, remember);
    setPending(false);
    if (!result) return;
    if (!result.ok) {
      setError(result.message);
      return;
    }
    // A request sent before the session expired may still be in flight.
    // invalidateQueries() would reuse it, and its 401 would leave the query
    // in error with no retry, so abort those first and refetch from scratch.
    const gen = authGeneration();
    await queryClient.cancelQueries();
    if (!canApplySession(gen)) return;
    void queryClient.invalidateQueries();
  }

  return (
    <>
      <div className="fixed inset-0 bg-black/60 z-[60]" aria-hidden="true" />
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={`${id}-title`}
        className={cn(
          "fixed z-[70] inset-0 m-auto",
          "w-full max-w-sm h-fit",
          "bg-surface border border-border rounded-lg shadow-xl",
        )}
      >
        <form onSubmit={(e) => void handleSubmit(e)} className="p-5 space-y-4">
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-accent" />
            <h2
              id={`${id}-title`}
              className="text-sm font-semibold text-text-primary"
            >
              Sign in
            </h2>
          </div>
          <p className="text-xs text-text-secondary">
            This server requires authentication.{" "}
            {oidcLabel ? "Sign in with your account, or" : "Sign in"} with an
            API key, e.g. one created with{" "}
            <code className="font-mono">scanorama apikeys create</code>.
          </p>

          {oidcLabel && (
            <>
              <Button
                type="button"
                className="w-full justify-center"
                onClick={() => window.location.assign(oidcLoginURL(remember))}
              >
                Sign in with {oidcLabel}
              </Button>
              <div className="flex items-center gap-2 text-xs text-text-muted">
                <span className="flex-1 border-t border-border" />
                or use an API key
                <span className="flex-1 border-t border-border" />
              </div>
            </>
          )}

          <div className="space-y-1">
            <label
              htmlFor={`${id}-key`}
              className="block text-xs font-medium text-text-secondary"
            >
              API key
            </label>
            <input
              id={`${id}-key`}
              type="password"
              autoComplete="current-password"
              autoFocus
              value={key}
              onChange={(e) => setKey(e.target.value)}
              className="w-full px-3 py-1.5 text-sm rounded border border-border bg-surface-raised text-text-primary focus:outline-none focus:ring-1 focus:ring-accent font-mono"
            />
          </div>

          <label className="flex items-center gap-2 text-xs text-text-secondary">
            <input
              type="checkbox"
              checked={remember}
              onChange={(e) => setRemember(e.target.checked)}
            />
            Remember on this device
          </label>

          {error && (
            <p role="alert" className="text-xs text-danger">
              {error}
            </p>
          )}

          <div className="flex justify-end">
            <Button type="submit" loading={pending}>
              Sign in
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}
