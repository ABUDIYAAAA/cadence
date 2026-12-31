"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { sponsorsService } from "@/services/sponsors.service";
import type { ApiError } from "@/types/api";
import type {
  CreateSponsorRequest,
  SponsorLogoUploadResponse,
  SponsorResponse,
  UpdateSponsorRequest,
} from "@/types/sponsors";

export const sponsorKeys = {
  all: (festSlug: string) => ["fests", festSlug, "sponsors"] as const,
};

export function useFestSponsors(
  festSlug: string,
  options?: { enabled?: boolean }
) {
  return useQuery<SponsorResponse[], ApiError>({
    queryKey: sponsorKeys.all(festSlug),
    queryFn: async () => {
      const res = await sponsorsService.list(festSlug);
      return res.sponsors ?? [];
    },
    enabled: Boolean(festSlug) && (options?.enabled ?? true),
    staleTime: 1000 * 30,
    refetchInterval: (query) =>
      query.state.data?.some((s) => s.logo_status === "processing")
        ? 3000
        : false,
  });
}

export function useCreateSponsor(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<SponsorResponse, ApiError, CreateSponsorRequest>({
    mutationFn: (payload) => sponsorsService.create(festSlug, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: sponsorKeys.all(festSlug) });
    },
  });
}

export function useUpdateSponsor(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<
    SponsorResponse,
    ApiError,
    { sponsorId: string; payload: UpdateSponsorRequest }
  >({
    mutationFn: ({ sponsorId, payload }) =>
      sponsorsService.update(festSlug, sponsorId, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: sponsorKeys.all(festSlug) });
    },
  });
}

export function useDeleteSponsor(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: (sponsorId) => sponsorsService.remove(festSlug, sponsorId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: sponsorKeys.all(festSlug) });
    },
  });
}

export function useUploadSponsorLogo(festSlug: string) {
  const queryClient = useQueryClient();
  return useMutation<
    SponsorLogoUploadResponse,
    ApiError,
    { sponsorId: string; file: File }
  >({
    mutationFn: ({ sponsorId, file }) =>
      sponsorsService.uploadLogo(festSlug, sponsorId, file),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: sponsorKeys.all(festSlug) });
    },
  });
}
