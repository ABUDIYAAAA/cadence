"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { notificationsService } from "@/services/notifications.service";
import type { ApiError } from "@/types/api";
import type {
  NotificationItem,
  NotificationPreferences,
  NotificationsListResponse,
  UpdateNotificationPreferencesRequest,
} from "@/types/notifications";

export const NOTIFICATION_KEYS = {
  list: ["notifications", "list"] as const,
  preferences: ["notifications", "preferences"] as const,
};

export function useNotifications(options?: { enabled?: boolean }) {
  return useQuery<NotificationsListResponse, ApiError>({
    queryKey: NOTIFICATION_KEYS.list,
    queryFn: () => notificationsService.list({ limit: 30 }),
    enabled: options?.enabled ?? true,
    staleTime: 1000 * 60,
  });
}

export function useNotificationPreferences(options?: { enabled?: boolean }) {
  return useQuery<NotificationPreferences, ApiError>({
    queryKey: NOTIFICATION_KEYS.preferences,
    queryFn: () => notificationsService.getPreferences(),
    enabled: options?.enabled ?? true,
    staleTime: 1000 * 60 * 5,
  });
}

export function useMarkNotificationRead() {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (id) => notificationsService.markRead(id),
    onSuccess: (_data, id) => {
      queryClient.setQueryData<NotificationsListResponse>(
        NOTIFICATION_KEYS.list,
        (prev) => {
          if (!prev) return prev;
          let decremented = false;
          const next = prev.notifications.map((n) => {
            if (n.id === id && !n.read_at) {
              decremented = true;
              return { ...n, read_at: new Date().toISOString() };
            }
            return n;
          });
          return {
            ...prev,
            notifications: next,
            unread_count: decremented
              ? Math.max(0, prev.unread_count - 1)
              : prev.unread_count,
          };
        }
      );
    },
  });
}

export function useMarkAllNotificationsRead() {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, void>({
    mutationFn: () => notificationsService.markAllRead(),
    onSuccess: () => {
      queryClient.setQueryData<NotificationsListResponse>(
        NOTIFICATION_KEYS.list,
        (prev) => {
          if (!prev) return prev;
          const now = new Date().toISOString();
          return {
            ...prev,
            unread_count: 0,
            notifications: prev.notifications.map((n) =>
              n.read_at ? n : { ...n, read_at: now }
            ),
          };
        }
      );
    },
  });
}

export function useUpdateNotificationPreferences() {
  const queryClient = useQueryClient();
  return useMutation<
    NotificationPreferences,
    ApiError,
    UpdateNotificationPreferencesRequest
  >({
    mutationFn: (payload) => notificationsService.updatePreferences(payload),
    onSuccess: (updated) => {
      queryClient.setQueryData(NOTIFICATION_KEYS.preferences, updated);
    },
  });
}

export function prependRealtimeNotification(
  queryClient: ReturnType<typeof useQueryClient>,
  item: NotificationItem
) {
  queryClient.setQueryData<NotificationsListResponse>(
    NOTIFICATION_KEYS.list,
    (prev) => {
      if (!prev) {
        return {
          notifications: [item],
          unread_count: item.read_at ? 0 : 1,
          limit: 30,
          offset: 0,
        };
      }
      if (prev.notifications.some((n) => n.id === item.id)) {
        return prev;
      }
      return {
        ...prev,
        notifications: [item, ...prev.notifications].slice(0, 50),
        unread_count: prev.unread_count + (item.read_at ? 0 : 1),
      };
    }
  );
}
