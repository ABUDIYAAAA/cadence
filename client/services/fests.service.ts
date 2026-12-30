import { apiClient } from "@/lib/api-client";
import type { SimpleMessageResponse } from "@/types/api";
import type {
  AddMemberRequest,
  AuditLogFilter,
  AuditLogsResponse,
  BulkAddMembersRequest,
  BulkAddMembersResponse,
  CheckSlugResponse,
  CreateFestRequest,
  CreateRoleRequest,
  FestResponse,
  GroupResponse,
  GroupsResponse,
  LogoUploadResponse,
  MemberResponse,
  MembersResponse,
  MyFestsResponse,
  PermissionsResponse,
  RolesResponse,
  TransferOwnershipRequest,
  UpdateFestRequest,
  UpdateMemberRolesRequest,
  UpdateRoleRequest,
} from "@/types/fests";

export const festsService = {
  async checkSlug(slug: string): Promise<CheckSlugResponse> {
    const { data } = await apiClient.get<CheckSlugResponse>(
      "/fests/check-slug",
      {
        params: { slug },
      }
    );
    return data;
  },

  async listMyFests(): Promise<MyFestsResponse> {
    const { data } = await apiClient.get<MyFestsResponse>("/fests/mine");
    return data;
  },

  async createFest(payload: CreateFestRequest): Promise<FestResponse> {
    const { data } = await apiClient.post<FestResponse>("/fests", payload);
    return data;
  },

  async getFest(slug: string): Promise<FestResponse> {
    const { data } = await apiClient.get<FestResponse>(
      `/fests/${encodeURIComponent(slug)}`
    );
    return data;
  },

  async updateFest(
    slug: string,
    payload: UpdateFestRequest
  ): Promise<FestResponse> {
    const { data } = await apiClient.patch<FestResponse>(
      `/fests/${encodeURIComponent(slug)}`,
      payload
    );
    return data;
  },

  async deleteFest(slug: string): Promise<SimpleMessageResponse> {
    const { data } = await apiClient.delete<SimpleMessageResponse>(
      `/fests/${encodeURIComponent(slug)}`
    );
    return data;
  },

  async uploadLogo(slug: string, file: File): Promise<LogoUploadResponse> {
    const formData = new FormData();
    formData.append("logo", file);

    const { data } = await apiClient.post<LogoUploadResponse>(
      `/fests/${encodeURIComponent(slug)}/logo`,
      formData,
      {
        headers: {
          "Content-Type": "multipart/form-data",
        },
      }
    );
    return data;
  },

  async listPermissions(slug: string): Promise<PermissionsResponse> {
    const { data } = await apiClient.get<PermissionsResponse>(
      `/fests/${encodeURIComponent(slug)}/permissions`
    );
    return data;
  },

  async listRoles(slug: string): Promise<RolesResponse> {
    const { data } = await apiClient.get<RolesResponse>(
      `/fests/${encodeURIComponent(slug)}/roles`
    );
    return data;
  },

  async createRole(
    slug: string,
    payload: CreateRoleRequest
  ): Promise<GroupResponse> {
    const { data } = await apiClient.post<GroupResponse>(
      `/fests/${encodeURIComponent(slug)}/roles`,
      payload
    );
    return data;
  },

  async updateRole(
    slug: string,
    roleId: string,
    payload: UpdateRoleRequest
  ): Promise<GroupResponse> {
    const { data } = await apiClient.patch<GroupResponse>(
      `/fests/${encodeURIComponent(slug)}/roles/${encodeURIComponent(roleId)}`,
      payload
    );
    return data;
  },

  async deleteRole(
    slug: string,
    roleId: string
  ): Promise<SimpleMessageResponse> {
    const { data } = await apiClient.delete<SimpleMessageResponse>(
      `/fests/${encodeURIComponent(slug)}/roles/${encodeURIComponent(roleId)}`
    );
    return data;
  },

  async listAuditLogs(
    slug: string,
    filter?: AuditLogFilter
  ): Promise<AuditLogsResponse> {
    const params: Record<string, string | number> = {};
    if (filter?.action) params.action = filter.action;
    if (filter?.actor_id) params.actor_id = filter.actor_id;
    if (filter?.target_type) params.target_type = filter.target_type;
    if (filter?.from) params.from = filter.from;
    if (filter?.to) params.to = filter.to;
    if (filter?.limit !== undefined) params.limit = filter.limit;
    if (filter?.offset !== undefined) params.offset = filter.offset;

    const { data } = await apiClient.get<AuditLogsResponse>(
      `/fests/${encodeURIComponent(slug)}/audit-logs`,
      { params }
    );
    return data;
  },

  async listGroups(slug: string): Promise<GroupsResponse> {
    const { data } = await apiClient.get<GroupsResponse>(
      `/fests/${encodeURIComponent(slug)}/groups`
    );
    return data;
  },

  async listMembers(slug: string): Promise<MembersResponse> {
    const { data } = await apiClient.get<MembersResponse>(
      `/fests/${encodeURIComponent(slug)}/members`
    );
    return data;
  },

  async addMember(
    slug: string,
    payload: AddMemberRequest
  ): Promise<MemberResponse> {
    const { data } = await apiClient.post<MemberResponse>(
      `/fests/${encodeURIComponent(slug)}/members`,
      payload
    );
    return data;
  },

  async bulkAddMembers(
    slug: string,
    payload: BulkAddMembersRequest
  ): Promise<BulkAddMembersResponse> {
    const { data } = await apiClient.post<BulkAddMembersResponse>(
      `/fests/${encodeURIComponent(slug)}/members/bulk`,
      payload
    );
    return data;
  },

  async updateMemberRoles(
    slug: string,
    memberId: string,
    payload: UpdateMemberRolesRequest
  ): Promise<MemberResponse> {
    const { data } = await apiClient.patch<MemberResponse>(
      `/fests/${encodeURIComponent(slug)}/members/${encodeURIComponent(memberId)}`,
      payload
    );
    return data;
  },

  async removeMember(
    slug: string,
    memberId: string
  ): Promise<SimpleMessageResponse> {
    const { data } = await apiClient.delete<SimpleMessageResponse>(
      `/fests/${encodeURIComponent(slug)}/members/${encodeURIComponent(memberId)}`
    );
    return data;
  },

  async transferOwnership(
    slug: string,
    payload: TransferOwnershipRequest
  ): Promise<FestResponse> {
    const { data } = await apiClient.post<FestResponse>(
      `/fests/${encodeURIComponent(slug)}/transfer-ownership`,
      payload
    );
    return data;
  },
};
