"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { tasksService } from "@/services/tasks.service";
import type { ApiError } from "@/types/api";
import type {
  CreateTaskRequest,
  TaskResponse,
  UpdateTaskRequest,
} from "@/types/tasks";

export const taskKeys = {
  all: (festSlug: string) => ["fests", festSlug, "tasks"] as const,
  list: (festSlug: string, mine: boolean) =>
    ["fests", festSlug, "tasks", mine ? "mine" : "all"] as const,
};

export function useFestTasks(
  festSlug: string,
  options?: { mine?: boolean; enabled?: boolean }
) {
  const mine = Boolean(options?.mine);
  return useQuery<TaskResponse[], ApiError>({
    queryKey: taskKeys.list(festSlug, mine),
    queryFn: async () => {
      const res = await tasksService.list(festSlug, {
        mine: mine ? true : undefined,
        limit: 200,
      });
      return res.tasks ?? [];
    },
    enabled: Boolean(festSlug) && (options?.enabled ?? true),
    staleTime: 1000 * 30,
  });
}

export function useCreateFestTask(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<TaskResponse, ApiError, CreateTaskRequest>({
    mutationFn: (payload) => tasksService.create(festSlug, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: taskKeys.all(festSlug) });
    },
  });
}

export function useUpdateFestTask(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<
    TaskResponse,
    ApiError,
    { taskId: string; payload: UpdateTaskRequest }
  >({
    mutationFn: ({ taskId, payload }) =>
      tasksService.update(festSlug, taskId, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: taskKeys.all(festSlug) });
    },
  });
}

export function useToggleFestTask(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<TaskResponse, ApiError, string>({
    mutationFn: (taskId) => tasksService.toggle(festSlug, taskId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: taskKeys.all(festSlug) });
    },
  });
}

export function useDeleteFestTask(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (taskId) => tasksService.remove(festSlug, taskId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: taskKeys.all(festSlug) });
    },
  });
}
