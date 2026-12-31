import { apiClient } from "@/lib/api-client";
import type {
  NotificationPreferences,
  NotificationsListResponse,
  UpdateNotificationPreferencesRequest,
} from "@/types/notifications";

export const notificationsService = {
  async list(params?: {
    unread?: boolean;
    limit?: number;
    offset?: number;
  }): Promise<NotificationsListResponse> {
    const { data } = await apiClient.get<NotificationsListResponse>(
      "/notifications",
      {
        params: {
          unread: params?.unread ? "true" : undefined,
          limit: params?.limit ?? 30,
          offset: params?.offset ?? 0,
        },
      }
    );
    return data;
  },

  async markRead(notificationId: string): Promise<void> {
    await apiClient.post(
      `/notifications/${encodeURIComponent(notificationId)}/read`
    );
  },

  async markAllRead(): Promise<void> {
    await apiClient.post("/notifications/read-all");
  },

  async getPreferences(): Promise<NotificationPreferences> {
    const { data } = await apiClient.get<NotificationPreferences>(
      "/notifications/preferences"
    );
    return data;
  },

  async updatePreferences(
    payload: UpdateNotificationPreferencesRequest
  ): Promise<NotificationPreferences> {
    const { data } = await apiClient.patch<NotificationPreferences>(
      "/notifications/preferences",
      payload
    );
    return data;
  },
};
