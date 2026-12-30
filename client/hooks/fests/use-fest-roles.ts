"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { festsService } from "@/services/fests.service";
import type { ApiError, SimpleMessageResponse } from "@/types/api";
import type {
  CreateRoleRequest,
  GroupResponse,
  PermissionCategoryResponse,
  UpdateRoleRequest,
} from "@/types/fests";
import { FESTS_QUERY_KEYS } from "./query-keys";

export function useFestPermissions(
  slug: string | null,
  options?: { enabled?: boolean }
) {
  return useQuery<PermissionCategoryResponse[], ApiError>({
    queryKey: FESTS_QUERY_KEYS.permissions(slug ?? ""),
    queryFn: async () => {
      const res = await festsService.listPermissions(slug!);
      return res.categories ?? [];
    },
    enabled: Boolean(slug) && (options?.enabled ?? true),
    staleTime: 1000 * 60 * 10,
  });
}

export function useFestRoles(
  slug: string | null,
  options?: { enabled?: boolean }
) {
  return useQuery<GroupResponse[], ApiError>({
    queryKey: FESTS_QUERY_KEYS.roles(slug ?? ""),
    queryFn: async () => {
      const res = await festsService.listRoles(slug!);
      return res.roles;
    },
    enabled: Boolean(slug) && (options?.enabled ?? true),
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

export function useCreateFestRole(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<GroupResponse, ApiError, CreateRoleRequest>({
    mutationFn: (payload) => festsService.createRole(slug, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.roles(slug) });
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.groups(slug) });
    },
  });
}

export function useUpdateFestRole(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<
    GroupResponse,
    ApiError,
    { roleId: string; payload: UpdateRoleRequest }
  >({
    mutationFn: ({ roleId, payload }) =>
      festsService.updateRole(slug, roleId, payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.roles(slug) });
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.groups(slug) });
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
    },
  });
}

export function useDeleteFestRole(slug: string) {
  const queryClient = useQueryClient();

  return useMutation<SimpleMessageResponse, ApiError, string>({
    mutationFn: (roleId) => festsService.deleteRole(slug, roleId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.roles(slug) });
      queryClient.invalidateQueries({ queryKey: FESTS_QUERY_KEYS.groups(slug) });
      queryClient.invalidateQueries({
        queryKey: FESTS_QUERY_KEYS.members(slug),
      });
    },
  });
}
