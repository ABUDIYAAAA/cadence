import { apiClient } from "@/lib/api-client";
import type {
  AddEventUserRequest,
  AddEventUserResponse,
  ApproveTeamIdentifier,
  BannerUploadResponse,
  BulkApproveTeamsResponse,
  CreateEventRequest,
  CreateTimelineItemRequest,
  EventOrganiserResponse,
  EventOrganisersResponse,
  EventResponse,
  EventsResponse,
  EventTimelineResponse,
  EventUsersResponse,
  FestTimelineParams,
  FestTimelineResponse,
  ImportEventUsersRequest,
  ImportEventUsersResponse,
  TimelineItemResponse,
  UpdateEventRequest,
  UpdateTimelineItemRequest,
} from "@/types/events";

function festEventsPath(festSlug: string): string {
  return `/fests/${encodeURIComponent(festSlug)}/events`;
}

export const eventsService = {
  async list(
    festSlug: string,
    params?: { status?: string; limit?: number; offset?: number }
  ): Promise<EventsResponse> {
    const { data } = await apiClient.get<EventsResponse>(
      festEventsPath(festSlug),
      { params }
    );
    return data;
  },

  async get(festSlug: string, eventSlug: string): Promise<EventResponse> {
    const { data } = await apiClient.get<EventResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}`
    );
    return data;
  },

  async create(
    festSlug: string,
    payload: CreateEventRequest
  ): Promise<EventResponse> {
    const { data } = await apiClient.post<EventResponse>(
      festEventsPath(festSlug),
      payload
    );
    return data;
  },

  async update(
    festSlug: string,
    eventSlug: string,
    payload: UpdateEventRequest
  ): Promise<EventResponse> {
    const { data } = await apiClient.patch<EventResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}`,
      payload
    );
    return data;
  },

  async remove(festSlug: string, eventSlug: string): Promise<void> {
    await apiClient.delete(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}`
    );
  },

  async uploadBanner(
    festSlug: string,
    eventSlug: string,
    file: File
  ): Promise<BannerUploadResponse> {
    const formData = new FormData();
    formData.append("banner", file);
    const { data } = await apiClient.post<BannerUploadResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/banner`,
      formData,
      {
        headers: {
          "Content-Type": "multipart/form-data",
        },
      }
    );
    return data;
  },

  /* --- Organisers --- */

  async listOrganisers(
    festSlug: string,
    eventSlug: string
  ): Promise<EventOrganisersResponse> {
    const { data } = await apiClient.get<EventOrganisersResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/organisers`
    );
    return data;
  },

  async addOrganiser(
    festSlug: string,
    eventSlug: string,
    memberId: string
  ): Promise<EventOrganiserResponse> {
    const { data } = await apiClient.post<EventOrganiserResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/organisers`,
      { member_id: memberId }
    );
    return data;
  },

  async removeOrganiser(
    festSlug: string,
    eventSlug: string,
    memberId: string
  ): Promise<void> {
    await apiClient.delete(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/organisers/${encodeURIComponent(memberId)}`
    );
  },

  /* --- Timeline --- */

  async getTimeline(
    festSlug: string,
    eventSlug: string
  ): Promise<EventTimelineResponse> {
    const { data } = await apiClient.get<EventTimelineResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/timeline`
    );
    return data;
  },

  async createTimelineItem(
    festSlug: string,
    eventSlug: string,
    payload: CreateTimelineItemRequest
  ): Promise<TimelineItemResponse> {
    const { data } = await apiClient.post<TimelineItemResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/timeline`,
      payload
    );
    return data;
  },

  async updateTimelineItem(
    festSlug: string,
    eventSlug: string,
    itemId: string,
    payload: UpdateTimelineItemRequest
  ): Promise<TimelineItemResponse> {
    const { data } = await apiClient.patch<TimelineItemResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/timeline/${encodeURIComponent(itemId)}`,
      payload
    );
    return data;
  },

  async deleteTimelineItem(
    festSlug: string,
    eventSlug: string,
    itemId: string
  ): Promise<void> {
    await apiClient.delete(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/timeline/${encodeURIComponent(itemId)}`
    );
  },

  async updateTimelineVisibility(
    festSlug: string,
    eventSlug: string,
    timelinePublic: boolean
  ): Promise<void> {
    await apiClient.patch(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/timeline/visibility`,
      { timeline_public: timelinePublic }
    );
  },

  /* --- Event Users (Allowlist) --- */

  async listUsers(
    festSlug: string,
    eventSlug: string
  ): Promise<EventUsersResponse> {
    const { data } = await apiClient.get<EventUsersResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/users`
    );
    return data;
  },

  async addUser(
    festSlug: string,
    eventSlug: string,
    payload: AddEventUserRequest
  ): Promise<AddEventUserResponse> {
    const { data } = await apiClient.post<AddEventUserResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/users`,
      payload
    );
    return data;
  },

  async importUsers(
    festSlug: string,
    eventSlug: string,
    payload: ImportEventUsersRequest
  ): Promise<ImportEventUsersResponse> {
    const { data } = await apiClient.post<ImportEventUsersResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/users/import`,
      payload
    );
    return data;
  },

  async removeUser(
    festSlug: string,
    eventSlug: string,
    allowId: string
  ): Promise<void> {
    await apiClient.delete(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/users/${encodeURIComponent(allowId)}`
    );
  },

  /* --- Bulk Team Approval --- */

  async bulkApproveTeams(
    festSlug: string,
    eventSlug: string,
    identifiers: ApproveTeamIdentifier[]
  ): Promise<BulkApproveTeamsResponse> {
    const { data } = await apiClient.post<BulkApproveTeamsResponse>(
      `${festEventsPath(festSlug)}/${encodeURIComponent(eventSlug)}/teams/approve-import`,
      { identifiers }
    );
    return data;
  },

  /* --- Fest-wide Unified Timeline --- */

  async getFestTimeline(
    festSlug: string,
    params?: FestTimelineParams
  ): Promise<FestTimelineResponse> {
    const { data } = await apiClient.get<FestTimelineResponse>(
      `/fests/${encodeURIComponent(festSlug)}/timeline`,
      { params }
    );
    return data;
  },
};
