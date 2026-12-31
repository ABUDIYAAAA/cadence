"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { eventsService } from "@/services/events.service";
import type { ApiError } from "@/types/api";
import type {
  BannerUploadResponse,
  CreateEventRequest,
  EventResponse,
  UpdateEventRequest,
} from "@/types/events";
import { eventKeys } from "./query-keys";

export function useFestEvents(
  festSlug: string,
  options?: { enabled?: boolean; status?: string }
) {
  return useQuery<EventResponse[], ApiError>({
    queryKey: eventKeys.list(festSlug, options?.status),
    queryFn: async () => {
      const res = await eventsService.list(festSlug, {
        status: options?.status,
        limit: 100,
      });
      return res.events ?? [];
    },
    enabled: Boolean(festSlug) && (options?.enabled ?? true),
    staleTime: 1000 * 30,
  });
}

export function useFestEvent(
  festSlug: string,
  eventSlug: string,
  options?: { enabled?: boolean }
) {
  return useQuery<EventResponse, ApiError>({
    queryKey: eventKeys.detail(festSlug, eventSlug),
    queryFn: () => eventsService.get(festSlug, eventSlug),
    enabled:
      Boolean(festSlug) && Boolean(eventSlug) && (options?.enabled ?? true),
    staleTime: 1000 * 30,
    refetchInterval: (query) =>
      query.state.data?.banner_status === "processing" ? 3000 : false,
  });
}

export function useCreateEvent(festSlug: string) {
  const queryClient = useQueryClient();

  return useMutation<EventResponse, ApiError, CreateEventRequest>({
    mutationFn: (payload) => eventsService.create(festSlug, payload),
    onSuccess: (created) => {
      queryClient.setQueryData(
        eventKeys.detail(festSlug, created.slug),
        created
      );
      queryClient.invalidateQueries({ queryKey: eventKeys.all(festSlug) });
    },
  });
}

export function useUpdateEvent(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();

  return useMutation<EventResponse, ApiError, UpdateEventRequest>({
    mutationFn: (payload) => eventsService.update(festSlug, eventSlug, payload),
    onSuccess: (updated) => {
      queryClient.setQueryData(
        eventKeys.detail(festSlug, updated.slug),
        updated
      );
      if (updated.slug !== eventSlug) {
        queryClient.removeQueries({
          queryKey: eventKeys.detail(festSlug, eventSlug),
        });
      }
      queryClient.invalidateQueries({ queryKey: eventKeys.all(festSlug) });
    },
  });
}

export function useDeleteEvent(festSlug: string) {
  const queryClient = useQueryClient();

  return useMutation<void, ApiError, string>({
    mutationFn: (eventSlug) => eventsService.remove(festSlug, eventSlug),
    onSuccess: (_data, eventSlug) => {
      queryClient.removeQueries({
        queryKey: eventKeys.detail(festSlug, eventSlug),
      });
      queryClient.invalidateQueries({ queryKey: eventKeys.all(festSlug) });
    },
  });
}

export function useUploadEventBanner(festSlug: string, eventSlug: string) {
  const queryClient = useQueryClient();

  return useMutation<BannerUploadResponse, ApiError, File>({
    mutationFn: (file) => eventsService.uploadBanner(festSlug, eventSlug, file),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: eventKeys.detail(festSlug, eventSlug),
      });
      queryClient.invalidateQueries({ queryKey: eventKeys.all(festSlug) });
    },
  });
}
