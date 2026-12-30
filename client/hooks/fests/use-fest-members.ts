"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { festsService } from "@/services/fests.service";
import type { ApiError, SimpleMessageResponse } from "@/types/api";
import type {
  AddMemberRequest,
  BulkAddMembersRequest,
  BulkAddMembersResponse,
  MemberResponse,
  UpdateMemberRolesRequest,
} from "@/types/fests";
import { FESTS_QUERY_KEYS } from "./query-keys";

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
