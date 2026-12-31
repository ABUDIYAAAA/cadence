"use client";

import React, { useEffect, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { Bell, CheckCheck, Clock, Settings2, CheckSquare } from "lucide-react";
import { useAuth } from "@/providers/auth-provider";
import { useRealtimeTopic } from "@/providers/realtime-provider";
import { useToast } from "@/providers/toast-provider";
import {
  prependRealtimeNotification,
  useMarkAllNotificationsRead,
  useMarkNotificationRead,
  useNotificationPreferences,
  useNotifications,
  useUpdateNotificationPreferences,
} from "@/hooks/use-notifications";
import type {
  NotificationItem,
  RealtimeNotificationPayload,
} from "@/types/notifications";

function timeAgo(iso: string): string {
  const diffSec = Math.max(
    0,
    Math.floor((Date.now() - new Date(iso).getTime()) / 1000)
  );
  if (diffSec < 60) return "just now";
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  return `${Math.floor(hrs / 24)}d ago`;
}

export function LiveNotificationBell() {
  const router = useRouter();
  const queryClient = useQueryClient();
  const toast = useToast();
  const { user, isAuthenticated } = useAuth();

  const [open, setOpen] = useState(false);
  const [showPrefs, setShowPrefs] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  const { data } = useNotifications({ enabled: isAuthenticated });
  const { data: prefs } = useNotificationPreferences({
    enabled: isAuthenticated && open && showPrefs,
  });

  const markRead = useMarkNotificationRead();
  const markAllRead = useMarkAllNotificationsRead();
  const updatePrefs = useUpdateNotificationPreferences();

  const userTopic = user?.id ? `user:${user.id}` : null;

  useRealtimeTopic(userTopic, (env) => {
    if (env.type !== "event" || !env.payload) return;
    const payload = env.payload as RealtimeNotificationPayload;
    if (payload.event === "notification.created" && payload.notification) {
      prependRealtimeNotification(queryClient, payload.notification);
      toast.info(payload.notification.body, payload.notification.title);
    }
  });

  useEffect(() => {
    if (!open) return;
    const handleOutside = (e: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(e.target as Node)
      ) {
        setOpen(false);
      }
    };
    const handleKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", handleOutside);
    document.addEventListener("keydown", handleKey);
    return () => {
      document.removeEventListener("mousedown", handleOutside);
      document.removeEventListener("keydown", handleKey);
    };
  }, [open]);

  if (!isAuthenticated || !user) return null;

  const notifications = data?.notifications ?? [];
  const unreadCount = data?.unread_count ?? 0;

  const handleClickNotification = (item: NotificationItem) => {
    if (!item.read_at) {
      markRead.mutate(item.id);
    }
    const festSlug = item.metadata?.fest_slug;
    setOpen(false);
    if (festSlug) {
      router.push(`/fests/${encodeURIComponent(festSlug)}/tasks`);
    }
  };

  return (
    <div className="relative" ref={containerRef}>
      <button
        type="button"
        onClick={() => setOpen((prev) => !prev)}
        aria-label="Notifications"
        aria-expanded={open}
        className="relative flex h-7 w-7 items-center justify-center rounded-[6px] text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)] active:scale-95 transition-colors cursor-pointer"
      >
        <Bell className="h-3.5 w-3.5" />
        {unreadCount > 0 && (
          <span className="absolute -top-0.5 -right-0.5 flex h-4 min-w-[16px] items-center justify-center rounded-full bg-[var(--color-blue)] px-1 text-[9px] font-bold text-white tabular-nums">
            {unreadCount > 9 ? "9+" : unreadCount}
          </span>
        )}
      </button>

      {open && (
        <div className="absolute right-0 mt-2 w-80 sm:w-96 origin-top-right rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] shadow-[var(--shadow-container)] z-50 overflow-hidden font-sans animate-in fade-in-0 zoom-in-95 duration-150">
          {/* Header */}
          <div className="flex items-center justify-between gap-2 border-b border-[var(--card-line)] px-3.5 py-2.5">
            <span className="text-xs font-semibold text-[var(--ink-primary)]">
              {showPrefs ? "Notification settings" : "Notifications"}
            </span>
            <div className="flex items-center gap-1">
              {!showPrefs && unreadCount > 0 && (
                <button
                  type="button"
                  onClick={() => markAllRead.mutate()}
                  disabled={markAllRead.isPending}
                  className="inline-flex items-center gap-1 rounded-[6px] px-2 py-1 text-[11px] font-medium text-[var(--color-blue)] hover:bg-[var(--card-solid-subtle)] transition-colors cursor-pointer"
                >
                  <CheckCheck className="h-3 w-3" />
                  <span>Mark all read</span>
                </button>
              )}
              <button
                type="button"
                onClick={() => setShowPrefs((prev) => !prev)}
                aria-label="Notification preferences"
                className={`flex h-6 w-6 items-center justify-center rounded-[6px] transition-colors cursor-pointer ${
                  showPrefs
                    ? "bg-[var(--card-solid-subtle)] text-[var(--ink-primary)]"
                    : "text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)]"
                }`}
              >
                <Settings2 className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>

          {showPrefs ? (
            <div className="p-3.5 space-y-2.5 text-xs">
              <label className="flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 p-3 cursor-pointer">
                <div>
                  <p className="font-medium text-[var(--ink-primary)]">
                    Task assigned
                  </p>
                  <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                    Notify me when someone assigns me a task.
                  </p>
                </div>
                <input
                  type="checkbox"
                  checked={prefs?.task_assigned_enabled ?? true}
                  disabled={updatePrefs.isPending}
                  onChange={(e) =>
                    updatePrefs.mutate({
                      task_assigned_enabled: e.target.checked,
                    })
                  }
                  className="mt-0.5 h-4 w-4 rounded accent-[var(--color-blue)] cursor-pointer"
                />
              </label>

              <label className="flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 p-3 cursor-pointer">
                <div>
                  <p className="font-medium text-[var(--ink-primary)]">
                    1-day deadline reminder
                  </p>
                  <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                    Send a reminder 24 hours before a task deadline.
                  </p>
                </div>
                <input
                  type="checkbox"
                  checked={prefs?.task_deadline_reminder_enabled ?? true}
                  disabled={updatePrefs.isPending}
                  onChange={(e) =>
                    updatePrefs.mutate({
                      task_deadline_reminder_enabled: e.target.checked,
                    })
                  }
                  className="mt-0.5 h-4 w-4 rounded accent-[var(--color-blue)] cursor-pointer"
                />
              </label>
            </div>
          ) : notifications.length === 0 ? (
            <div className="px-4 py-10 text-center text-xs text-[var(--ink-tertiary)]">
              You&apos;re all caught up.
            </div>
          ) : (
            <div className="max-h-80 overflow-y-auto divide-y divide-[var(--card-line)]">
              {notifications.map((item) => {
                const unread = !item.read_at;
                const isReminder = item.type === "task.deadline_reminder";
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => handleClickNotification(item)}
                    className={`w-full flex items-start gap-2.5 px-3.5 py-3 text-left transition-colors hover:bg-[var(--card-solid-subtle)]/70 cursor-pointer ${
                      unread ? "bg-[var(--color-blue-dim)]/25" : ""
                    }`}
                  >
                    <span
                      className={`mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-[6px] ${
                        isReminder
                          ? "bg-[var(--color-amber-dim)] text-[var(--color-amber)]"
                          : "bg-[var(--color-blue-dim)] text-[var(--color-blue)]"
                      }`}
                    >
                      {isReminder ? (
                        <Clock className="h-3.5 w-3.5" />
                      ) : (
                        <CheckSquare className="h-3.5 w-3.5" />
                      )}
                    </span>
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex items-center justify-between gap-2">
                        <p className="text-xs font-semibold text-[var(--ink-primary)] truncate">
                          {item.title}
                        </p>
                        <span className="shrink-0 text-[10px] text-[var(--ink-tertiary)] tabular-nums">
                          {timeAgo(item.created_at)}
                        </span>
                      </div>
                      <p className="text-[11px] text-[var(--ink-secondary)] line-clamp-2">
                        {item.body}
                      </p>
                    </div>
                    {unread && (
                      <span className="mt-2 h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--color-blue)]" />
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
