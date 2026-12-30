"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { festsService } from "@/services/fests.service";
import type { ApiError, SimpleMessageResponse } from "@/types/api";
import type {
  AddMemberRequest,
  BulkAddMembersRequest,
  BulkAddMembersResponse,
  CheckSlugResponse,
  CreateFestRequest,
  FestResponse,
  GroupResponse,
  LogoUploadResponse,
  MemberResponse,
  MyFestResponse,
  TransferOwnershipRequest,
  UpdateFestRequest,
  UpdateMemberRolesRequest,
} from "@/types/fests";

export const FESTS_QUERY_KEYS = {
  all: ["fests"] as const,
  mine: () => ["fests", "mine"] as const,
  detail: (slug: string) => ["fests", "detail", slug] as const,
  checkSlug: (slug: string) => ["fests", "check-slug", slug] as const,
  groups: (slug: string) => ["fests", "groups", slug] as const,
  members: (slug: string) => ["fests", "members", slug] as const,
};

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

export function useFestGroups(
  slug: string | null,
  options?: { enabled?: boolean }
) {
  return useQuery<GroupResponse[], ApiError>({
    queryKey: FESTS_QUERY_KEYS.groups(slug ?? ""),
    queryFn: async () => {
      const res = await festsService.listGroups(slug!);
      return res.groups;
    },
    enabled: Boolean(slug) && (options?.enabled ?? true),
  });
}

export function useFestMembers(
  slug: string | null,
  options?: { enabled?: boolean }
) {
  return useQuery<MemberResponse[], ApiError>({
    queryKey: FESTS_QUERY_KEYS.members(slug ?? ""),
    queryFn: async () => {
      const res = await festsService.listMembers(slug!);
      return res.members;
    },
    enabled: Boolean(slug) && (options?.enabled ?? true),
  });
}

export function useAddFestMember(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<MemberResponse, ApiError, AddMemberRequest>({
    mutationFn: (payload) => festsService.addMember(slug, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
    },
  });
}

export function useBulkAddFestMembers(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<BulkAddMembersResponse, ApiError, BulkAddMembersRequest>({
    mutationFn: (payload) => festsService.bulkAddMembers(slug, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
    },
  });
}

export function useUpdateFestMemberRoles(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<
    MemberResponse,
    ApiError,
    { memberId: string; payload: UpdateMemberRolesRequest }
  >({
    mutationFn: ({ memberId, payload }) =>
      festsService.updateMemberRoles(slug, memberId, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
    },
  });
}

export function useRemoveFestMember(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<SimpleMessageResponse, ApiError, string>({
    mutationFn: (memberId) => festsService.removeMember(slug, memberId),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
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
