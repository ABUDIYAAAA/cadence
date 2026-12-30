import { API_BASE_URL, apiClient } from "@/lib/api-client";
import { buildLoginUrl } from "@/lib/oauth-callback";
import type {
  MessageResponse,
  PreferencesResponse,
  RevokeSessionsResponse,
  SessionsResponse,
  UpdatePreferencesRequest,
  UserResponse,
} from "@/types/auth";

export const authService = {
  getLoginUrl(redirectPath?: string | null): string {
    return buildLoginUrl(API_BASE_URL, redirectPath);
  },

  async me(): Promise<UserResponse> {
    const { data } = await apiClient.get<UserResponse>("/auth/me");
    return data;
  },

  async refresh(): Promise<MessageResponse> {
    const { data } = await apiClient.post<MessageResponse>("/auth/refresh");
    return data;
  },

  async logout(): Promise<MessageResponse> {
    const { data } = await apiClient.post<MessageResponse>("/auth/logout");
    return data;
  },

  async updatePreferences(
    payload: UpdatePreferencesRequest
  ): Promise<PreferencesResponse> {
    const { data } = await apiClient.patch<PreferencesResponse>(
      "/auth/preferences",
      payload
    );
    return data;
  },

  async listSessions(): Promise<SessionsResponse> {
    const { data } = await apiClient.get<SessionsResponse>("/auth/sessions");
    return data;
  },

  async revokeSession(sessionId: string): Promise<MessageResponse> {
    const { data } = await apiClient.delete<MessageResponse>(
      `/auth/sessions/${encodeURIComponent(sessionId)}`
    );
    return data;
  },

  async revokeSessions(
    includeCurrent = false
  ): Promise<RevokeSessionsResponse> {
    const { data } = await apiClient.delete<RevokeSessionsResponse>(
      "/auth/sessions",
      {
        params: includeCurrent ? { include_current: "true" } : undefined,
      }
    );
    return data;
  },
};
