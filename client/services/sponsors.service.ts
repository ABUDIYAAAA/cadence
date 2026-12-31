import { apiClient } from "@/lib/api-client";
import type {
  CreateSponsorRequest,
  SponsorLogoUploadResponse,
  SponsorResponse,
  SponsorsResponse,
  UpdateSponsorRequest,
} from "@/types/sponsors";

function festSponsorsPath(festSlug: string): string {
  return `/fests/${encodeURIComponent(festSlug)}/sponsors`;
}

export const sponsorsService = {
  async list(festSlug: string): Promise<SponsorsResponse> {
    const { data } = await apiClient.get<SponsorsResponse>(
      festSponsorsPath(festSlug),
      { params: { limit: 100 } }
    );
    return data;
  },

  async create(
    festSlug: string,
    payload: CreateSponsorRequest
  ): Promise<SponsorResponse> {
    const { data } = await apiClient.post<SponsorResponse>(
      festSponsorsPath(festSlug),
      payload
    );
    return data;
  },

  async update(
    festSlug: string,
    sponsorId: string,
    payload: UpdateSponsorRequest
  ): Promise<SponsorResponse> {
    const { data } = await apiClient.patch<SponsorResponse>(
      `${festSponsorsPath(festSlug)}/${encodeURIComponent(sponsorId)}`,
      payload
    );
    return data;
  },

  async remove(festSlug: string, sponsorId: string): Promise<void> {
    await apiClient.delete(
      `${festSponsorsPath(festSlug)}/${encodeURIComponent(sponsorId)}`
    );
  },

  async uploadLogo(
    festSlug: string,
    sponsorId: string,
    file: File
  ): Promise<SponsorLogoUploadResponse> {
    const formData = new FormData();
    formData.append("logo", file);
    const { data } = await apiClient.post<SponsorLogoUploadResponse>(
      `${festSponsorsPath(festSlug)}/${encodeURIComponent(sponsorId)}/logo`,
      formData,
      {
        headers: {
          "Content-Type": "multipart/form-data",
        },
      }
    );
    return data;
  },
};
