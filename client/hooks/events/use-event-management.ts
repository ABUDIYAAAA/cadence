"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { eventsService } from "@/services/events.service";
import { tasksService } from "@/services/tasks.service";
import type { ApiError } from "@/types/api";
import type {
  AddEventUserRequest,
  AddEventUserResponse,
  ApproveTeamIdentifier,
  BulkApproveTeamsResponse,
  CreateTimelineItemRequest,
  EventOrganiserResponse,
  EventTimelineResponse,
  EventUserResponse,
  ImportEventUsersRequest,
  ImportEventUsersResponse,
  TimelineItemResponse,
  UpdateTimelineItemRequest,
} from "@/types/events";
import type {
  CreateTaskRequest,
  TaskResponse,
  UpdateTaskRequest,
} from "@/types/tasks";
import { eventKeys } from "./query-keys";

const organisersKey = (festSlug: string, eventSlug: string) =>
  ["fests", festSlug, "events", "organisers", eventSlug] as const;

const timelineKey = (festSlug: string, eventSlug: string) =>
  ["fests", festSlug, "events", "timeline", eventSlug] as const;

const eventTasksKey = (festSlug: string, eventId: string) =>
  ["fests", festSlug, "tasks", "event", eventId] as const;

/* --- Organisers --- */

export function useEventOrganisers(
  festSlug: string,
  eventSlug: string,
  options?: { enabled?: boolean }
) {
  return useQuery<EventOrganiserResponse[], ApiError>({
    queryKey: organisersKey(festSlug, eventSlug),
    queryFn: async () => {
      const res = await eventsService.listOrganisers(festSlug, eventSlug);
      return res.organisers ?? [];
    },
    enabled:
      Boolean(festSlug) && Boolean(eventSlug) && (options?.enabled ?? true),
  });
}

export function useAddEventOrganiser(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<EventOrganiserResponse, ApiError, string>({
    mutationFn: (memberId) =>
      eventsService.addOrganiser(festSlug, eventSlug, memberId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: organisersKey(festSlug, eventSlug),
      });
    },
  });
}

export function useRemoveEventOrganiser(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (memberId) =>
      eventsService.removeOrganiser(festSlug, eventSlug, memberId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: organisersKey(festSlug, eventSlug),
      });
    },
  });
}

/* --- Timeline --- */

export function useEventTimeline(
  festSlug: string,
  eventSlug: string,
  options?: { enabled?: boolean }
) {
  return useQuery<EventTimelineResponse, ApiError>({
    queryKey: timelineKey(festSlug, eventSlug),
    queryFn: () => eventsService.getTimeline(festSlug, eventSlug),
    enabled:
      Boolean(festSlug) && Boolean(eventSlug) && (options?.enabled ?? true),
  });
}

export function useCreateTimelineItem(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<TimelineItemResponse, ApiError, CreateTimelineItemRequest>({
    mutationFn: (payload) =>
      eventsService.createTimelineItem(festSlug, eventSlug, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: timelineKey(festSlug, eventSlug),
      });
    },
  });
}

export function useUpdateTimelineItem(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<
    TimelineItemResponse,
    ApiError,
    { itemId: string; payload: UpdateTimelineItemRequest }
  >({
    mutationFn: ({ itemId, payload }) =>
      eventsService.updateTimelineItem(festSlug, eventSlug, itemId, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: timelineKey(festSlug, eventSlug),
      });
    },
  });
}

export function useDeleteTimelineItem(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (itemId) =>
      eventsService.deleteTimelineItem(festSlug, eventSlug, itemId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: timelineKey(festSlug, eventSlug),
      });
    },
  });
}

export function useUpdateTimelineVisibility(
  festSlug: string,
  eventSlug: string
) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, boolean>({
    mutationFn: (timelinePublic) =>
      eventsService.updateTimelineVisibility(
        festSlug,
        eventSlug,
        timelinePublic
      ),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: timelineKey(festSlug, eventSlug),
      });
      queryClient.invalidateQueries({
        queryKey: eventKeys.detail(festSlug, eventSlug),
      });
    },
  });
}

/* --- Event Tasks --- */

export function useEventTasks(
  festSlug: string,
  eventId: string,
  options?: { enabled?: boolean }
) {
  return useQuery<TaskResponse[], ApiError>({
    queryKey: eventTasksKey(festSlug, eventId),
    queryFn: async () => {
      const res = await tasksService.list(festSlug, {
        linked_type: "event",
        linked_id: eventId,
        limit: 100,
      });
      return res.tasks ?? [];
    },
    enabled: Boolean(festSlug) && Boolean(eventId) && (options?.enabled ?? true),
  });
}

export function useCreateEventTask(festSlug: string, eventId: string) {
  const queryClient = useQueryClient();
  return useMutation<TaskResponse, ApiError, Omit<CreateTaskRequest, "linked_type" | "linked_id">>({
    mutationFn: (payload) =>
      tasksService.create(festSlug, {
        ...payload,
        linked_type: "event",
        linked_id: eventId,
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventTasksKey(festSlug, eventId),
      });
    },
  });
}

export function useUpdateEventTask(festSlug: string, eventId: string) {
  const queryClient = useQueryClient();
  return useMutation<
    TaskResponse,
    ApiError,
    { taskId: string; payload: UpdateTaskRequest }
  >({
    mutationFn: ({ taskId, payload }) =>
      tasksService.update(festSlug, taskId, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventTasksKey(festSlug, eventId),
      });
    },
  });
}

export function useToggleEventTask(festSlug: string, eventId: string) {
  const queryClient = useQueryClient();
  return useMutation<TaskResponse, ApiError, string>({
    mutationFn: (taskId) => tasksService.toggle(festSlug, taskId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventTasksKey(festSlug, eventId),
      });
    },
  });
}

export function useDeleteEventTask(festSlug: string, eventId: string) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (taskId) => tasksService.remove(festSlug, taskId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventTasksKey(festSlug, eventId),
      });
    },
  });
}

/* --- Event Users (Allowlist) --- */

const eventUsersKey = (festSlug: string, eventSlug: string) =>
  ["fests", festSlug, "events", "users", eventSlug] as const;

export function useEventUsers(
  festSlug: string,
  eventSlug: string,
  options?: { enabled?: boolean }
) {
  return useQuery<EventUserResponse[], ApiError>({
    queryKey: eventUsersKey(festSlug, eventSlug),
    queryFn: async () => {
      const res = await eventsService.listUsers(festSlug, eventSlug);
      return res.users ?? [];
    },
    enabled:
      Boolean(festSlug) && Boolean(eventSlug) && (options?.enabled ?? true),
  });
}

export function useAddEventUser(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<AddEventUserResponse, ApiError, AddEventUserRequest>({
    mutationFn: (payload) => eventsService.addUser(festSlug, eventSlug, payload),
    onSuccess: (res) => {
      if (!res.requires_confirmation) {
        queryClient.invalidateQueries({
          queryKey: eventUsersKey(festSlug, eventSlug),
        });
        queryClient.invalidateQueries({
          queryKey: ["fests", festSlug, "members"],
        });
      }
    },
  });
}

export function useImportEventUsers(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<ImportEventUsersResponse, ApiError, ImportEventUsersRequest>({
    mutationFn: (payload) =>
      eventsService.importUsers(festSlug, eventSlug, payload),
    onSuccess: (res) => {
      if (!res.requires_confirmation) {
        queryClient.invalidateQueries({
          queryKey: eventUsersKey(festSlug, eventSlug),
        });
        queryClient.invalidateQueries({
          queryKey: ["fests", festSlug, "members"],
        });
      }
    },
  });
}

export function useRemoveEventUser(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (allowId) => eventsService.removeUser(festSlug, eventSlug, allowId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventUsersKey(festSlug, eventSlug),
      });
    },
  });
}

/* --- Bulk Team Approval --- */

export function useBulkApproveTeams(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<BulkApproveTeamsResponse, ApiError, ApproveTeamIdentifier[]>({
    mutationFn: (identifiers) =>
      eventsService.bulkApproveTeams(festSlug, eventSlug, identifiers),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventKeys.detail(festSlug, eventSlug),
      });
    },
  });
}
