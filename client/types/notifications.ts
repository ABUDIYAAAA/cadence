export type NotificationType = "task.assigned" | "task.deadline_reminder";

export interface TaskNotificationMetadata {
  task_id?: string;
  task_title?: string;
  fest_slug?: string;
  fest_name?: string;
  priority?: string;
  deadline?: string | null;
}

export interface NotificationItem {
  id: string;
  user_id: string;
  fest_id?: string | null;
  type: NotificationType | string;
  title: string;
  body: string;
  metadata?: TaskNotificationMetadata & Record<string, unknown>;
  read_at?: string | null;
  created_at: string;
}

export interface NotificationsListResponse {
  notifications: NotificationItem[];
  unread_count: number;
  limit: number;
  offset: number;
}

export interface NotificationPreferences {
  task_assigned_enabled: boolean;
  task_deadline_reminder_enabled: boolean;
  updated_at: string;
}

export interface UpdateNotificationPreferencesRequest {
  task_assigned_enabled?: boolean;
  task_deadline_reminder_enabled?: boolean;
}

export interface RealtimeNotificationPayload {
  event: "notification.created";
  notification: NotificationItem;
}
