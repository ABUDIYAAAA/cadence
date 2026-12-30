import type { UserResponse } from "@/types/auth";

export type OAuthCallbackResult =
  | {
      status: "success";
      redirectPath: string | null;
    }
  | {
      status: "error";
      code: string;
      message: string;
      retryAfter?: string;
    };

const ERROR_MESSAGES: Record<string, string> = {
  access_denied: "Sign-in was cancelled or access was denied.",
  missing_state_or_code:
    "Incomplete sign-in response. Please try signing in again.",
  invalid_oauth_state:
    "Your sign-in session expired or became invalid. Please try again.",
  invalid_device:
    "Device verification failed. Please enable cookies and try signing in again.",
  invalid_id_token:
    "Could not verify your identity token. Please try signing in again.",
  rate_limited:
    "Too many sign-in attempts right now. Please wait a moment and try again.",
  auth_unavailable:
    "The identity provider is temporarily unavailable. Please try again shortly.",
  auth_failed:
    "Authentication failed due to a server error. Please try again.",
};

export function isSafeRelativeRedirect(
  path: string | null | undefined
): path is string {
  if (!path) return false;
  return (
    path.startsWith("/") &&
    !path.startsWith("//") &&
    !path.includes("\\")
  );
}

function isAuthLoopPath(path: string): boolean {
  return (
    path === "/" ||
    path.startsWith("/login") ||
    path.startsWith("/auth/login") ||
    path.startsWith("/auth/callback")
  );
}

/**
 * Returns the workspace URL for a fest slug.
 */
export function getWorkspaceRoute(slug: string): string {
  return `/fests/${encodeURIComponent(slug)}`;
}

/**
 * Resolves where to send an authenticated user:
 * - If they have a saved `current_workspace`, push directly to that workspace URL.
 * - Otherwise, send them to `/fests` (My Fests).
 */
export function getPostAuthRoute(
  user: UserResponse | null | undefined,
  explicitRedirect?: string | null
): string {
  if (
    explicitRedirect &&
    isSafeRelativeRedirect(explicitRedirect) &&
    !isAuthLoopPath(explicitRedirect)
  ) {
    return explicitRedirect;
  }

  const workspace = user?.preferences?.current_workspace?.trim();
  if (workspace) {
    return getWorkspaceRoute(workspace);
  }

  return "/fests";
}

export function buildLoginUrl(
  apiBaseUrl: string,
  redirectPath?: string | null
): string {
  const base = apiBaseUrl.replace(/\/+$/, "");
  const safeRedirect =
    isSafeRelativeRedirect(redirectPath) && !isAuthLoopPath(redirectPath)
      ? redirectPath
      : "/";
  return `${base}/auth/login?redirect=${encodeURIComponent(safeRedirect)}`;
}

export function getOAuthErrorMessage(
  code?: string | null,
  retryAfter?: string | null
): string {
  const base =
    (code && ERROR_MESSAGES[code]) ||
    (code
      ? `Authentication failed (${code.replace(/_/g, " ")}).`
      : ERROR_MESSAGES.auth_failed);

  if (retryAfter && /^\d+$/.test(retryAfter)) {
    return `${base} Retry in ${retryAfter}s.`;
  }
  return base;
}

/**
 * Parses the v3 backend OAuth callback query parameters:
 * - Success: `?redirect=<path>` (no `error` parameter)
 * - Error: `?error=<code>&retry_after=<seconds>`
 */
export function parseOAuthCallbackParams(
  params: URLSearchParams | { get(name: string): string | null }
): OAuthCallbackResult {
  const errorParam = params.get("error");
  const retryAfter = params.get("retry_after") || undefined;

  if (errorParam) {
    return {
      status: "error",
      code: errorParam,
      message: getOAuthErrorMessage(errorParam, retryAfter),
      retryAfter,
    };
  }

  const rawRedirect = params.get("redirect");
  const redirectPath =
    isSafeRelativeRedirect(rawRedirect) && !isAuthLoopPath(rawRedirect)
      ? rawRedirect
      : null;

  return {
    status: "success",
    redirectPath,
  };
}
