"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { festsService } from "@/services/fests.service";
import type { ApiError, SimpleMessageResponse } from "@/types/api";
import type {
  CheckSlugResponse,
  CreateFestRequest,
  FestResponse,
  LogoUploadResponse,
  MyFestResponse,
  TransferOwnershipRequest,
  UpdateFestRequest,
} from "@/types/fests";
import { FESTS_QUERY_KEYS } from "./query-keys";

export function useMyFests(options?: { enabled?: boolean }) {
  return useQuery<MyFestResponse[], ApiError>({
    queryKey: FESTS_QUERY_KEYS.mine(),
    queryFn: async () => {
      const res = await festsService.listMyFests();
      return res.fests;
    },
    enabled: options?.enabled ?? true,
  });
}

export function useFest(slug: string | null, options?: { enabled?: boolean }) {
  return useQuery<FestResponse, ApiError>({
    queryKey: FESTS_QUERY_KEYS.detail(slug ?? ""),
    queryFn: () => festsService.getFest(slug!),
    enabled: Boolean(slug) && (options?.enabled ?? true),
  });
}

export function useCheckSlug(slug: string, options?: { enabled?: boolean }) {
  const normalized = slug.trim().toLowerCase();
  return useQuery<CheckSlugResponse, ApiError>({
    queryKey: FESTS_QUERY_KEYS.checkSlug(normalized),
    queryFn: () => festsService.checkSlug(normalized),
    enabled: normalized.length >= 2 && (options?.enabled ?? true),
    staleTime: 1000 * 15,
    retry: false,
  });
}

export function useCreateFest() {
  const queryClient = useQueryClient();

  return useMutation<FestResponse, ApiError, CreateFestRequest>({
    mutationFn: (payload) => festsService.createFest(payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.mine() });
    },
  });
}

export function useUpdateFest(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<FestResponse, ApiError, UpdateFestRequest>({
    mutationFn: (payload) => festsService.updateFest(slug, payload),
    onSuccess: (updated) => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.mine() });
      queryClient.setQueryData(FESTS_QUERY_KEYS.detail(updated.slug), updated);
    },
  });
}

export function useDeleteFest() {
  const queryClient = useQueryClient();

  return useMutation<SimpleMessageResponse, ApiError, string>({
    mutationFn: (slug) => festsService.deleteFest(slug),
    onSuccess: (_res, slug) => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.mine() });
      queryClient.removeQueries({ queryKey: FESTS_QUERY_KEYS.detail(slug) });
    },
  });
}

export function useUploadFestLogo(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<LogoUploadResponse, ApiError, File>({
    mutationFn: (file) => festsService.uploadLogo(slug, file),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.mine() });
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.detail(slug) });
    },
  });
}

export function useTransferFestOwnership(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<FestResponse, ApiError, TransferOwnershipRequest>({
    mutationFn: (payload) => festsService.transferOwnership(slug, payload),
    onSuccess: (updated) => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.mine() });
      queryClient.setQueryData(FESTS_QUERY_KEYS.detail(updated.slug), updated);
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
    },
  });
}
