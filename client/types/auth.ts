export type ThemePreference = "light" | "dark" | "system";

export interface AuthURLResponse {
  url: string;
}

export interface PreferencesResponse {
  theme: ThemePreference;
  current_workspace: string | null;
}

export interface UpdatePreferencesRequest {
  theme?: ThemePreference;
  /** Pass "" to clear current_workspace on the backend. */
  current_workspace?: string;
}

export interface UserResponse {
  id: string;
  email: string;
  name: string;
  preferences: PreferencesResponse;
  created_at: string;
}

export interface AuthResponse {
  user: UserResponse;
  message: string;
}

export interface SessionResponse {
  id: string;
  device_id: string;
  user_agent?: string | null;
  ip_address?: string | null;
  created_at: string;
  expires_at: string;
  is_current: boolean;
}

export interface SessionsResponse {
  sessions: SessionResponse[];
}

export interface RevokeSessionsResponse {
  revoked: number;
  message: string;
}

export interface MessageResponse {
  message: string;
}
