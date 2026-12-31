export type WsConnectionState =
  | "idle"
  | "connecting"
  | "connected"
  | "reconnecting"
  | "paused";

export interface WsEnvelope<T = unknown> {
  type:
    | "subscribe"
    | "unsubscribe"
    | "subscribed"
    | "unsubscribed"
    | "event"
    | "presence.update"
    | "error"
    | "ping"
    | "pong";
  topic?: string;
  id?: string;
  payload?: T;
  ts?: number;
}

export interface PresencePayload {
  online_count: number;
}

export interface WsTicketResponse {
  ticket: string;
  expires_in_seconds: number;
}
