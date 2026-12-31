export type EventStatus = "draft" | "published" | "archived";
export type EventVisibility = "public" | "restricted";
export type ParticipationMode = "solo" | "team";
export type WaitlistPromotionMode = "manual" | "auto_fifo";
export type BannerStatus = "none" | "processing" | "ready" | "failed";

export interface EventPreferencesRequest {
  waitlist_promotion_mode?: WaitlistPromotionMode;
  allow_reregister?: boolean;
  disband_team_on_cancel?: boolean;
}

export interface EventPreferencesResponse {
  waitlist_promotion_mode: WaitlistPromotionMode;
  allow_reregister: boolean;
  disband_team_on_cancel: boolean;
  updated_at: string;
}

export interface POCResponse {
  member_id: string;
  user_id?: string | null;
  email: string;
  name?: string | null;
}

export interface LinkedSponsorResponse {
  id: string;
  name: string;
  title: string;
  website_url: string | null;
  logo_url: string | null;
  logo_status: string;
  sort_order: number;
}

export interface EventLinkResponse {
  id: string;
  title: string;
  url: string;
  sort_order?: number;
}

export interface EventFileResponse {
  id: string;
  title: string;
  file_url?: string | null;
  mime_type?: string | null;
  size_bytes?: number;
}

export interface AllowedUserResponse {
  id: string;
  user_id?: string | null;
  email: string;
  pending: boolean;
}

export interface AllowedRoleResponse {
  id: string;
  name: string;
}

export interface EventResponse {
  id: string;
  fest_id: string;
  slug: string;
  name: string;
  description: string;
  venue: string;
  start_time: string;
  end_time: string;
  reg_start: string | null;
  reg_end: string | null;
  max_capacity: number | null;
  waitlist_enabled: boolean;
  banner_url: string | null;
  banner_status: BannerStatus;
  first_prize: string | null;
  second_prize: string | null;
  third_prize: string | null;
  timeline_public: boolean;
  status: EventStatus;
  visibility: EventVisibility;
  participation_mode: ParticipationMode;
  can_form_teams: boolean;
  min_team_size: number;
  max_team_size: number;
  teams_require_approval: boolean;
  allow_multiple_teams: boolean;
  preferences: EventPreferencesResponse;
  pocs: POCResponse[];
  sponsors: LinkedSponsorResponse[];
  links: EventLinkResponse[];
  files: EventFileResponse[];
  allowed_users?: AllowedUserResponse[];
  allowed_roles?: AllowedRoleResponse[];
  created_at: string;
  updated_at: string;
}

export interface EventsResponse {
  events: EventResponse[];
  limit: number;
  offset: number;
}

export interface CreateEventRequest {
  name: string;
  status: EventStatus;
  start_time: string;
  end_time: string;
  slug?: string;
  description?: string;
  venue?: string;
  visibility?: EventVisibility;
  participation_mode?: ParticipationMode;
}

export interface UpdateEventRequest {
  name?: string;
  slug?: string;
  description?: string;
  venue?: string;
  start_time?: string;
  end_time?: string;
  reg_start?: string | null;
  reg_end?: string | null;
  max_capacity?: number | null;
  waitlist_enabled?: boolean;
  first_prize?: string | null;
  second_prize?: string | null;
  third_prize?: string | null;
  timeline_public?: boolean;
  status?: EventStatus;
  visibility?: EventVisibility;
  participation_mode?: ParticipationMode;
  can_form_teams?: boolean;
  min_team_size?: number;
  max_team_size?: number;
  teams_require_approval?: boolean;
  allow_multiple_teams?: boolean;
  preferences?: EventPreferencesRequest;
  sponsor_ids?: string[];
}

export interface BannerUploadResponse {
  job_id: string;
  status: BannerStatus;
}

/* --- Organisers --- */

export interface EventOrganiserResponse {
  member_id: string;
  user_id?: string | null;
  email: string;
  name?: string | null;
  added_by?: string | null;
  created_at: string;
}

export interface EventOrganisersResponse {
  organisers: EventOrganiserResponse[];
}

/* --- Timeline --- */

export interface TimelineItemResponse {
  id: string;
  event_id: string;
  title: string;
  description: string;
  venue: string;
  start_time: string;
  end_time: string | null;
  sort_order: number;
  created_at: string;
  updated_at: string;
}

export interface EventTimelineResponse {
  timeline_public: boolean;
  items: TimelineItemResponse[];
}

export interface CreateTimelineItemRequest {
  title: string;
  description?: string;
  venue?: string;
  start_time: string;
  end_time?: string | null;
  sort_order?: number;
}

export interface UpdateTimelineItemRequest {
  title?: string;
  description?: string;
  venue?: string;
  start_time?: string;
  end_time?: string | null;
  sort_order?: number;
}

/* --- Event Users (Allowlist) & Backfill Confirmation --- */

export interface MissingFestMember {
  email: string;
  name?: string;
}

export interface EventUserResponse {
  id: string;
  user_id?: string | null;
  email: string;
  name?: string | null;
  pending: boolean;
  in_fest: boolean;
}

export interface EventUsersResponse {
  users: EventUserResponse[];
}

export interface AddEventUserRequest {
  email: string;
  name?: string;
  confirm_add_to_fest?: boolean;
}

export interface AddEventUserResponse {
  requires_confirmation?: boolean;
  warning?: string;
  missing_fest_members?: MissingFestMember[];
  added_to_fest?: boolean;
  user?: EventUserResponse;
}

export interface ImportEventUsersRequest {
  confirm_add_to_fest?: boolean;
  users: Array<{ email: string; name?: string }>;
}

export interface ImportEventUserResult {
  email: string;
  status: "added" | "skipped" | "error";
  added_to_fest?: boolean;
  pending?: boolean;
  error?: string;
}

export interface ImportEventUsersResponse {
  requires_confirmation?: boolean;
  warning?: string;
  missing_fest_members?: MissingFestMember[];
  added_count: number;
  skipped_count: number;
  error_count: number;
  fest_added_count: number;
  results: ImportEventUserResult[];
}

/* --- Bulk Team Approval --- */

export interface ApproveTeamIdentifier {
  team_name?: string;
  leader_email?: string;
  email?: string;
}

export interface BulkApproveTeamResult {
  identifier: string;
  team_id?: string;
  team_name?: string;
  registration_id?: string;
  status: "approved" | "waitlisted" | "skipped" | "not_found" | "error";
  error?: string;
}

export interface BulkApproveTeamsResponse {
  approved_count: number;
  waitlisted_count: number;
  skipped_count: number;
  not_found_count: number;
  error_count: number;
  results: BulkApproveTeamResult[];
}

/* --- Fest-wide Unified Timeline & Conflict Detection --- */

export type TimelineEntryKind = "event" | "timeline_item" | "task";
export type TimelineConflictType = "venue" | "time";

export interface FestTimelineEntry {
  kind: TimelineEntryKind;
  id: string;
  title: string;
  description?: string;
  venue?: string;
  start_time?: string | null;
  end_time?: string | null;
  status?: string;
  priority?: string;
  event_id?: string;
  event_slug?: string;
  event_name?: string;
  linked_type?: string | null;
  linked_id?: string | null;
  sort_order?: number;
  has_venue_conflict?: boolean;
  has_time_overlap?: boolean;
}

export interface TimelineConflictRef {
  kind: TimelineEntryKind;
  id: string;
  title: string;
  venue?: string;
  event_id?: string;
  event_slug?: string;
  event_name?: string;
  start_time: string;
  end_time: string;
}

export interface TimelineConflict {
  id: string;
  type: TimelineConflictType;
  venue?: string;
  overlap_start: string;
  overlap_end: string;
  entries: TimelineConflictRef[];
}

export interface FestTimelineSummary {
  total_events: number;
  total_timeline_items: number;
  total_tasks: number;
  venue_conflict_count: number;
  time_overlap_count: number;
  venues: string[];
}

export interface FestTimelineResponse {
  fest_id: string;
  fest_slug: string;
  fest_name: string;
  start_date: string | null;
  end_date: string | null;
  items: FestTimelineEntry[];
  unscheduled_tasks?: FestTimelineEntry[];
  conflicts: TimelineConflict[];
  summary: FestTimelineSummary;
}

export interface FestTimelineParams {
  from?: string;
  to?: string;
  types?: string;
  venue?: string;
  conflicts_only?: boolean;
  include_unscheduled?: boolean;
}



