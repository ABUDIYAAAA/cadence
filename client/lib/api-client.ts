import axios, {
  type AxiosError,
  type AxiosInstance,
  type InternalAxiosRequestConfig,
} from "axios";
import type { ApiError } from "@/types/api";
import { getQueryClient } from "@/lib/query-client";

const rawBaseUrl =
  process.env.NEXT_PUBLIC_API_URL_V3 ||
  process.env.NEXT_PUBLIC_API_URL ||
  "http://localhost:8080/api/v3";

// Unified API v3 base URL (auto-upgrades legacy /v1 or /v2 env values to /v3).
export const API_BASE_URL = rawBaseUrl
  .replace(/\/+$/, "")
  .replace(/\/v[12]$/, "/v3");

export const API_ORIGIN = (() => {
  try {
    return new URL(API_BASE_URL).origin;
  } catch {
    return "";
  }
})();

/**
 * Resolves a backend-returned media URL (e.g. `/api/v3/media/...`) to a full URL
 * reachable from the browser when the API runs on a separate origin.
 */
export function resolveMediaUrl(url: string | null | undefined): string | null {
  if (!url) return null;
  if (
    url.startsWith("http://") ||
    url.startsWith("https://") ||
    url.startsWith("data:") ||
    url.startsWith("blob:")
  ) {
    return url;
  }
  if (url.startsWith("/") && API_ORIGIN) {
    return `${API_ORIGIN}${url}`;
  }
  return url;
}

export const apiClient: AxiosInstance = axios.create({
  baseURL: API_BASE_URL,
  withCredentials: true,
  headers: {
    "Content-Type": "application/json",
    Accept: "application/json",
  },
});

let refreshPromise: Promise<void> | null = null;

/**
 * Endpoints that must NEVER trigger a silent token refresh on 401.
 * `/auth/me` is intentionally excluded so an expired access token silently
 * rotates via `/auth/refresh` and retries `/auth/me`.
 */
function isNonRefreshableAuthRoute(url?: string): boolean {
  if (!url) return false;
  return (
    url.includes("/auth/login") ||
    url.includes("/auth/callback") ||
    url.includes("/auth/refresh") ||
    url.includes("/auth/logout")
  );
}

function isPublicAuthPage(pathname: string): boolean {
  return (
    pathname === "/" ||
    pathname.startsWith("/login") ||
    pathname.startsWith("/auth/login") ||
    pathname.startsWith("/auth/callback")
  );
}

/**
 * Single-flight token refresh shared by all concurrent 401 responses.
 */
async function performTokenRefresh(): Promise<void> {
  if (!refreshPromise) {
    refreshPromise = axios
      .post(`${API_BASE_URL}/auth/refresh`, null, {
        withCredentials: true,
        headers: { Accept: "application/json" },
      })
      .then(() => undefined)
      .finally(() => {
        refreshPromise = null;
      });
  }
  return refreshPromise;
}

type ErrorBody = {
  error?: string;
  message?: string;
  code?: string;
  retry_after?: string;
  details?: Record<string, string>;
};

const handleResponseError = async (error: AxiosError<ErrorBody>) => {
  const originalRequest = error.config as
    | (InternalAxiosRequestConfig & { _retry?: boolean })
    | undefined;

  if (
    error.response?.status === 401 &&
    originalRequest &&
    !originalRequest._retry &&
    !isNonRefreshableAuthRoute(originalRequest.url)
  ) {
    originalRequest._retry = true;

    try {
      await performTokenRefresh();
      return apiClient(originalRequest);
    } catch {
      // Mark user unauthenticated without calling qc.clear(), which would
      // force mounted observers (like useCurrentUser) to immediately refetch
      // /auth/me and cause a refresh loop.
      try {
        const qc = getQueryClient();
        qc.setQueryData(["auth", "me"], null);
      } catch {
        // Ignore if query client is unavailable
      }

      if (
        typeof window !== "undefined" &&
        !isPublicAuthPage(window.location.pathname)
      ) {
        const nextPath = `${window.location.pathname}${window.location.search}`;
        const loginUrl =
          nextPath && nextPath !== "/"
            ? `/login?redirect=${encodeURIComponent(nextPath)}`
            : "/login";
        window.location.assign(loginUrl);
      }

      return Promise.reject(formatApiError(error));
    }
  }

  return Promise.reject(formatApiError(error));
};

apiClient.interceptors.response.use((response) => response, handleResponseError);

export function formatApiError(error: AxiosError<ErrorBody>): ApiError {
  if (error.response?.data) {
    const headerRetryAfter = error.response.headers?.["retry-after"];
    return {
      error:
        error.response.data.error ||
        error.response.data.message ||
        "An unexpected error occurred",
      details: error.response.data.details,
      status: error.response.status,
      code: error.response.data.code,
      retryAfter:
        error.response.data.retry_after ||
        (typeof headerRetryAfter === "string" ? headerRetryAfter : undefined),
      body:
        typeof error.response.data === "object"
          ? (error.response.data as Record<string, unknown>)
          : undefined,
    };
  }

  if (error.request) {
    return {
      error: "Unable to reach server. Please check your network connection.",
      status: 0,
    };
  }

  return {
    error: error.message || "An unexpected error occurred",
  };
}
