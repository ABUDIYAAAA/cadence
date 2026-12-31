export type FestStatus = "draft" | "active" | "archived";

export type LogoStatus = "none" | "processing" | "ready" | "failed";

export type FestPermission =
  | "fest.read"
  | "fest.update"
  | "fest.delete"
  | "fest.logo.upload"
  | "fest.members.read"
  | "fest.members.add"
  | "fest.members.update"
  | "fest.members.remove"
  | "fest.roles.read"
  | "fest.roles.create"
  | "fest.roles.update"
  | "fest.roles.delete"
  | "fest.events.read"
  | "fest.events.create"
  | "fest.events.update"
  | "fest.events.delete"
  | "fest.sponsors.read"
  | "fest.sponsors.create"
  | "fest.sponsors.update"
  | "fest.sponsors.delete"
  | "fest.audit.read"
  | (string & {});

export interface CreateFestRequest {
  name: string;
  slug?: string;
  start_date?: string | null;
  end_date?: string | null;
}

export interface UpdateFestRequest {
  name?: string;
  slug?: string;
  start_date?: string | null;
  end_date?: string | null;
}

export interface AddMemberRequest {
  email: string;
  name?: string;
  role_ids?: string[];
  group_ids?: string[];
}

export interface UpdateMemberRolesRequest {
  role_ids?: string[];
  group_ids?: string[];
}

export interface BulkAddMemberItem {
  email: string;
  name?: string;
  role_ids?: string[];
  group_ids?: string[];
}

export interface BulkAddMembersRequest {
  members: BulkAddMemberItem[];
}

export interface BulkAddMemberError {
  index: number;
  email: string;
  reason: string;
}

export interface BulkAddMembersResponse {
  added: MemberResponse[];
  skipped: string[];
  errors: BulkAddMemberError[];
}

export interface TransferOwnershipRequest {
  member_id: string;
}

export interface CreateRoleRequest {
  name: string;
  is_organiser: boolean;
  permissions: string[];
}

export interface UpdateRoleRequest {
  name?: string;
  is_organiser?: boolean;
  permissions?: string[];
}

export interface PermissionResponse {
  key: string;
  description: string;
}

export interface PermissionCategoryResponse {
  key: string;
  label: string;
  permissions: PermissionResponse[];
}

export interface PermissionsResponse {
  categories: PermissionCategoryResponse[];
}

export interface RolesResponse {
  roles: GroupResponse[];
}

export interface CheckSlugResponse {
  slug: string;
  valid: boolean;
  available: boolean;
  reason?: string | null;
  suggestion?: string | null;
}

export interface FestResponse {
  id: string;
  slug: string;
  name: string;
  logo_url: string | null;
  logo_status: LogoStatus;
  start_date: string | null;
  end_date: string | null;
  status: FestStatus;
  owner_id: string;
  created_at: string;
  updated_at: string;
}

export interface MyFestResponse extends FestResponse {
  is_owner: boolean;
  is_organiser: boolean;
  groups: string[];
  permissions: string[];
}

export interface MyFestsResponse {
  fests: MyFestResponse[];
}

export interface GroupResponse {
  id: string;
  name: string;
  is_system: boolean;
  is_organiser: boolean;
  permissions: string[];
  created_at: string;
}

export interface GroupsResponse {
  groups: GroupResponse[];
}

export interface MemberResponse {
  id: string;
  user_id: string | null;
  email: string;
  name?: string | null;
  pending: boolean;
  groups: GroupResponse[];
  created_at: string;
}

export interface MembersResponse {
  members: MemberResponse[];
}

export interface LogoUploadResponse {
  job_id: string;
  status: LogoStatus;
}

export interface AuditLogFilter {
  action?: string;
  actor_id?: string;
  target_type?: string;
  from?: string;
  to?: string;
  limit?: number;
  offset?: number;
}

export interface AuditLogResponse {
  id: string;
  fest_id: string;
  actor_id?: string | null;
  actor_email?: string | null;
  action: string;
  target_type: string;
  target_id?: string | null;
  description: string;
  metadata?: Record<string, unknown> | null;
  device_id?: string | null;
  user_agent?: string | null;
  ip_address?: string | null;
  created_at: string;
}

export interface AuditLogsResponse {
  logs: AuditLogResponse[];
  total: number;
  limit: number;
  offset: number;
}
