import type { LogoStatus } from "./fests";

export interface SponsorResponse {
  id: string;
  fest_id: string;
  name: string;
  title: string;
  website_url: string | null;
  logo_url: string | null;
  logo_status: LogoStatus;
  sort_order: number;
  created_at: string;
  updated_at: string;
}

export interface SponsorsResponse {
  sponsors: SponsorResponse[];
  limit: number;
  offset: number;
}

export interface CreateSponsorRequest {
  name: string;
  title: string;
  website_url?: string | null;
  sort_order?: number;
}

export interface UpdateSponsorRequest {
  name?: string;
  title?: string;
  website_url?: string | null;
  sort_order?: number;
}

export interface SponsorLogoUploadResponse {
  job_id: string;
  status: LogoStatus;
}
