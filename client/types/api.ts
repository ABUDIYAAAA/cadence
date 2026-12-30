export interface ApiError {
  error: string;
  details?: Record<string, string>;
  status?: number;
  code?: string;
  retryAfter?: string;
  body?: Record<string, unknown>;
}

export interface SimpleMessageResponse {
  message: string;
}
