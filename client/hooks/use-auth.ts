"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { authService } from "@/services/auth.service";
import type { ApiError } from "@/types/api";
import type {
  MessageResponse,
  PreferencesResponse,
  RevokeSessionsResponse,
  SessionsResponse,
  UpdatePreferencesRequest,
  UserResponse,
} from "@/types/auth";

export const AUTH_QUERY_KEY = ["auth", "me"] as const;
export const SESSIONS_QUERY_KEY = ["auth", "sessions"] as const;

export function useCurrentUser() {
  return useQuery<UserResponse | null, ApiError>({
    queryKey: AUTH_QUERY_KEY,
    queryFn: async () => {
      try {
        return await authService.me();
      } catch (err) {
        const apiErr = err as ApiError;
        if (apiErr?.status === 401) {
          return null;
        }
        throw err;
      }
    },
    retry: false,
    staleTime: 1000 * 60 * 5,
  });
}

export function useUpdatePreferences() {
  const queryClient = useQueryClient();

  return useMutation<
    PreferencesResponse,
    ApiError,
    UpdatePreferencesRequest,
    { previousUser: UserResponse | null | undefined }
  >({
    mutationFn: (payload) => authService.updatePreferences(payload),
    onMutate: async (payload) => {
      await queryClient.cancelQueries({ queryKey: AUTH_QUERY_KEY });
      const previousUser = queryClient.getQueryData<UserResponse | null>(
        AUTH_QUERY_KEY
      );

      if (previousUser) {
        const nextTheme = payload.theme ?? previousUser.preferences.theme;
        const nextWorkspace =
          payload.current_workspace !== undefined
            ? payload.current_workspace.trim() || null
            : previousUser.preferences.current_workspace;

        queryClient.setQueryData<UserResponse>(AUTH_QUERY_KEY, {
          ...previousUser,
          preferences: {
            theme: nextTheme,
            current_workspace: nextWorkspace,
          },
        });
      }

      return { previousUser };
    },
    onError: (_err, _payload, context) => {
      if (context?.previousUser !== undefined) {
        queryClient.setQueryData(AUTH_QUERY_KEY, context.previousUser);
      }
    },
    onSuccess: (prefs) => {
      queryClient.setQueryData<UserResponse | null>(AUTH_QUERY_KEY, (prev) =>
        prev ? { ...prev, preferences: prefs } : prev
      );
    },
  });
}

export function useLogout() {
  const queryClient = useQueryClient();

  return useMutation<MessageResponse, ApiError, void>({
    mutationFn: () => authService.logout(),
    onSettled: () => {
      queryClient.setQueryData(AUTH_QUERY_KEY, null);
      queryClient.removeQueries({
        predicate: (query) => query.queryKey[0] !== "auth",
      });
    },
  });
}

export function useSessions(options?: { enabled?: boolean }) {
  return useQuery<SessionsResponse, ApiError>({
    queryKey: SESSIONS_QUERY_KEY,
    queryFn: () => authService.listSessions(),
    enabled: options?.enabled ?? true,
  });
}

export function useRevokeSession() {
  const queryClient = useQueryClient();

  return useMutation<MessageResponse, ApiError, string>({
    mutationFn: (sessionId) => authService.revokeSession(sessionId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: SESSIONS_QUERY_KEY });
    },
  });
}

export function useRevokeSessions() {
  const queryClient = useQueryClient();

  return useMutation<RevokeSessionsResponse, ApiError, boolean>({
    mutationFn: (includeCurrent) => authService.revokeSessions(includeCurrent),
    onSuccess: (_data, includeCurrent) => {
      if (includeCurrent) {
        queryClient.setQueryData(AUTH_QUERY_KEY, null);
      } else {
        queryClient.invalidateQueries({ queryKey: SESSIONS_QUERY_KEY });
      }
    },
  });
}
