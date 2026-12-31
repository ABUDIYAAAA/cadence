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

