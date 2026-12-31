"use client";

import { API_BASE_URL, apiClient } from "@/lib/api-client";
import type {
  WsConnectionState,
  WsEnvelope,
  WsTicketResponse,
} from "@/types/realtime";

const CHANNEL_NAME = "cadence:ws:v1";
const LEADER_HEARTBEAT_MS = 3_000;
const LEADER_TIMEOUT_MS = 7_500;
const HIDDEN_GRACE_MS = 60_000;
const MIN_BACKOFF_MS = 1_000;
const MAX_BACKOFF_MS = 30_000;

type Listener = (env: WsEnvelope) => void;
type StateListener = (state: WsConnectionState) => void;

type BroadcastMsg =
  | { kind: "leader.heartbeat"; tabId: string; state: WsConnectionState }
  | { kind: "leader.resign"; tabId: string }
  | { kind: "tab.visibility"; tabId: string; visible: boolean }
  | { kind: "topic.subscribe"; tabId: string; topic: string }
  | { kind: "topic.unsubscribe"; tabId: string; topic: string }
  | { kind: "ws.message"; env: WsEnvelope };

function buildWsUrl(ticket: string): string {
  const wsBase = API_BASE_URL.replace(/^http:\/\//i, "ws://").replace(
    /^https:\/\//i,
    "wss://"
  );
  return `${wsBase}/ws?ticket=${encodeURIComponent(ticket)}`;
}

/**
 * Browser-efficient WebSocket manager:
 * - Elects a single leader tab via BroadcastChannel so N open tabs share 1 WebSocket.
 * - Closes the WebSocket after 60s when ALL tabs are hidden, and reconnects immediately on focus.
 * - Acquires single-use Redis tickets via apiClient (automatically inheriting 401 silent refresh).
 */
export class RealtimeClient {
  private readonly tabId =
    typeof crypto !== "undefined" && crypto.randomUUID
      ? crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(36).slice(2)}`;

  private channel: BroadcastChannel | null = null;
  private ws: WebSocket | null = null;
  private running = false;
  private isLeader = false;
  private state: WsConnectionState = "idle";

  private lastLeaderSeen = 0;
  private reconnectAttempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private leaderHeartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private leaderCheckTimer: ReturnType<typeof setInterval> | null = null;
  private hiddenGraceTimer: ReturnType<typeof setTimeout> | null = null;

  // Local topic listeners in this tab.
  private readonly listeners = new Map<string, Set<Listener>>();
  private readonly stateListeners = new Set<StateListener>();

  // Leader-only tracking of remote tabs' visibility and topics.
  private readonly tabVisibility = new Map<string, boolean>();
  private readonly remoteTopics = new Map<string, Set<string>>();

  private onVisibilityChangeBound = () => this.handleVisibilityChange();
  private onBeforeUnloadBound = () => this.handleBeforeUnload();

  start(): void {
    if (this.running || typeof window === "undefined") return;
    this.running = true;

    const visible = !document.hidden;
    this.tabVisibility.set(this.tabId, visible);

    if (typeof BroadcastChannel !== "undefined") {
      this.channel = new BroadcastChannel(CHANNEL_NAME);
      this.channel.onmessage = (e: MessageEvent<BroadcastMsg>) =>
        this.handleBroadcast(e.data);
    }

    document.addEventListener("visibilitychange", this.onVisibilityChangeBound);
    window.addEventListener("beforeunload", this.onBeforeUnloadBound);

    this.postBroadcast({
      kind: "tab.visibility",
      tabId: this.tabId,
      visible,
    });

    if (!this.channel) {
      // Fallback when BroadcastChannel is unsupported: this tab acts as its own leader.
      this.becomeLeader();
      return;
    }

    // Brief election window so an existing leader can announce itself via heartbeat.
    this.lastLeaderSeen = Date.now();
    this.leaderCheckTimer = setInterval(() => {
      if (!this.running || this.isLeader) return;
      if (Date.now() - this.lastLeaderSeen > LEADER_TIMEOUT_MS) {
        this.becomeLeader();
      }
    }, 1_500);

    // If no leader answers within 400ms on first load, claim leadership.
    setTimeout(() => {
      if (!this.running || this.isLeader) return;
      if (this.state === "idle") {
        this.becomeLeader();
      }
    }, 400);
  }

  stop(): void {
    if (!this.running) return;
    this.running = false;

    if (typeof document !== "undefined") {
      document.removeEventListener(
        "visibilitychange",
        this.onVisibilityChangeBound
      );
    }
    if (typeof window !== "undefined") {
      window.removeEventListener("beforeunload", this.onBeforeUnloadBound);
    }

    if (this.isLeader) {
      this.postBroadcast({ kind: "leader.resign", tabId: this.tabId });
    }
    this.clearTimers();
    this.closeSocket();
    this.channel?.close();
    this.channel = null;
    this.isLeader = false;
    this.tabVisibility.clear();
    this.remoteTopics.clear();
    this.setState("idle");
  }

  getState(): WsConnectionState {
    return this.state;
  }

  onStateChange(listener: StateListener): () => void {
    this.stateListeners.add(listener);
    listener(this.state);
    return () => {
      this.stateListeners.delete(listener);
    };
  }

  subscribe(topic: string, listener: Listener): () => void {
    let set = this.listeners.get(topic);
    const isNewLocal = !set || set.size === 0;
    if (!set) {
      set = new Set();
      this.listeners.set(topic, set);
    }
    set.add(listener);

    if (isNewLocal) {
      if (this.isLeader) {
        this.sendFrame({ type: "subscribe", topic });
      } else {
        this.postBroadcast({
          kind: "topic.subscribe",
          tabId: this.tabId,
          topic,
        });
      }
    }

    return () => {
      const current = this.listeners.get(topic);
      if (!current) return;
      current.delete(listener);
      if (current.size === 0) {
        this.listeners.delete(topic);
        if (this.isLeader) {
          if (!this.isTopicNeededByAnyTab(topic)) {
            this.sendFrame({ type: "unsubscribe", topic });
          }
        } else {
          this.postBroadcast({
            kind: "topic.unsubscribe",
            tabId: this.tabId,
            topic,
          });
        }
      }
    };
  }

  private setState(next: WsConnectionState): void {
    if (this.state === next) return;
    this.state = next;
    for (const cb of this.stateListeners) {
      cb(next);
    }
    if (this.isLeader) {
      this.postBroadcast({
        kind: "leader.heartbeat",
        tabId: this.tabId,
        state: this.state,
      });
    }
  }

  private becomeLeader(): void {
    if (this.isLeader || !this.running) return;
    this.isLeader = true;

    if (this.leaderHeartbeatTimer) clearInterval(this.leaderHeartbeatTimer);
    this.leaderHeartbeatTimer = setInterval(() => {
      this.postBroadcast({
        kind: "leader.heartbeat",
        tabId: this.tabId,
        state: this.state,
      });
    }, LEADER_HEARTBEAT_MS);

    this.evaluateVisibilityAndConnect();
  }

  private anyTabVisible(): boolean {
    for (const vis of this.tabVisibility.values()) {
      if (vis) return true;
    }
    return false;
  }

  private handleVisibilityChange(): void {
    if (!this.running) return;
    const visible = !document.hidden;
    this.tabVisibility.set(this.tabId, visible);
    this.postBroadcast({
      kind: "tab.visibility",
      tabId: this.tabId,
      visible,
    });
    if (this.isLeader) {
      this.evaluateVisibilityAndConnect();
    }
  }

  private handleBeforeUnload(): void {
    if (this.isLeader) {
      this.postBroadcast({ kind: "leader.resign", tabId: this.tabId });
      this.closeSocket();
    }
  }

  private evaluateVisibilityAndConnect(): void {
    if (!this.isLeader || !this.running) return;

    if (this.anyTabVisible()) {
      if (this.hiddenGraceTimer) {
        clearTimeout(this.hiddenGraceTimer);
        this.hiddenGraceTimer = null;
      }
      if (!this.ws || this.ws.readyState === WebSocket.CLOSED) {
        void this.connect();
      }
      return;
    }

    // All tabs hidden -> schedule graceful disconnect after 60s.
    if (!this.hiddenGraceTimer) {
      this.hiddenGraceTimer = setTimeout(() => {
        this.hiddenGraceTimer = null;
        if (!this.anyTabVisible() && this.isLeader) {
          if (this.reconnectTimer) {
            clearTimeout(this.reconnectTimer);
            this.reconnectTimer = null;
          }
          this.closeSocket();
          this.setState("paused");
        }
      }, HIDDEN_GRACE_MS);
    }
  }

  private async connect(): Promise<void> {
    if (!this.running || !this.isLeader || !this.anyTabVisible()) return;
    if (
      this.ws &&
      (this.ws.readyState === WebSocket.OPEN ||
        this.ws.readyState === WebSocket.CONNECTING)
    ) {
      return;
    }

    this.setState(this.reconnectAttempt > 0 ? "reconnecting" : "connecting");

    let ticket: string;
    try {
      const { data } = await apiClient.post<WsTicketResponse>("/ws/ticket");
      ticket = data.ticket;
    } catch {
      this.scheduleReconnect();
      return;
    }

    if (!this.running || !this.isLeader || !this.anyTabVisible()) return;

    const socket = new WebSocket(buildWsUrl(ticket));
    this.ws = socket;

    socket.onopen = () => {
      if (this.ws !== socket) return;
      this.reconnectAttempt = 0;
      this.setState("connected");
      // Re-subscribe all active topics across local + follower tabs.
      for (const topic of this.allActiveTopics()) {
        this.sendFrame({ type: "subscribe", topic });
      }
    };

    socket.onmessage = (event) => {
      if (typeof event.data !== "string") return;
      let env: WsEnvelope;
      try {
        env = JSON.parse(event.data) as WsEnvelope;
      } catch {
        return;
      }
      this.dispatchLocal(env);
      this.postBroadcast({ kind: "ws.message", env });
    };

    socket.onclose = () => {
      if (this.ws !== socket) return;
      this.ws = null;
      if (this.running && this.isLeader && this.anyTabVisible()) {
        this.scheduleReconnect();
      }
    };

    socket.onerror = () => {
      socket.close();
    };
  }

  private scheduleReconnect(): void {
    if (!this.running || !this.isLeader || !this.anyTabVisible()) return;
    if (this.reconnectTimer) return;

    this.setState("reconnecting");
    const base = Math.min(
      MAX_BACKOFF_MS,
      MIN_BACKOFF_MS * Math.pow(2, this.reconnectAttempt)
    );
    const jitter = Math.floor(Math.random() * 500);
    this.reconnectAttempt = Math.min(this.reconnectAttempt + 1, 6);

    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      void this.connect();
    }, base + jitter);
  }

  private handleBroadcast(msg: BroadcastMsg): void {
    if (!this.running || !msg) return;
    switch (msg.kind) {
      case "leader.heartbeat":
        if (msg.tabId !== this.tabId) {
          this.lastLeaderSeen = Date.now();
          if (this.isLeader && msg.tabId < this.tabId) {
            // Tie-breaker: lower tabId stays leader; yield cleanly.
            this.isLeader = false;
            if (this.leaderHeartbeatTimer) {
              clearInterval(this.leaderHeartbeatTimer);
              this.leaderHeartbeatTimer = null;
            }
            this.closeSocket();
          }
          if (!this.isLeader) {
            this.setState(msg.state);
            // Sync our local topics to the leader.
            for (const topic of this.listeners.keys()) {
              this.postBroadcast({
                kind: "topic.subscribe",
                tabId: this.tabId,
                topic,
              });
            }
          }
        }
        break;

      case "leader.resign":
        if (!this.isLeader && msg.tabId !== this.tabId) {
          this.lastLeaderSeen = 0;
          setTimeout(() => {
            if (this.running && !this.isLeader && this.lastLeaderSeen === 0) {
              this.becomeLeader();
            }
          }, Math.floor(Math.random() * 250));
        }
        break;

      case "tab.visibility":
        this.tabVisibility.set(msg.tabId, msg.visible);
        if (this.isLeader) {
          this.evaluateVisibilityAndConnect();
        }
        break;

      case "topic.subscribe":
        if (this.isLeader && msg.tabId !== this.tabId) {
          let set = this.remoteTopics.get(msg.tabId);
          if (!set) {
            set = new Set();
            this.remoteTopics.set(msg.tabId, set);
          }
          set.add(msg.topic);
          this.sendFrame({ type: "subscribe", topic: msg.topic });
        }
        break;

      case "topic.unsubscribe":
        if (this.isLeader && msg.tabId !== this.tabId) {
          const set = this.remoteTopics.get(msg.tabId);
          set?.delete(msg.topic);
          if (!this.isTopicNeededByAnyTab(msg.topic)) {
            this.sendFrame({ type: "unsubscribe", topic: msg.topic });
          }
        }
        break;

      case "ws.message":
        this.dispatchLocal(msg.env);
        break;
    }
  }

  private dispatchLocal(env: WsEnvelope): void {
    if (!env.topic) return;
    const set = this.listeners.get(env.topic);
    if (!set) return;
    for (const cb of set) {
      cb(env);
    }
  }

  private isTopicNeededByAnyTab(topic: string): boolean {
    if (this.listeners.has(topic)) return true;
    for (const set of this.remoteTopics.values()) {
      if (set.has(topic)) return true;
    }
    return false;
  }

  private allActiveTopics(): Set<string> {
    const out = new Set<string>(this.listeners.keys());
    for (const set of this.remoteTopics.values()) {
      for (const topic of set) out.add(topic);
    }
    return out;
  }

  private sendFrame(env: WsEnvelope): void {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(env));
    }
  }

  private postBroadcast(msg: BroadcastMsg): void {
    try {
      this.channel?.postMessage(msg);
    } catch {
      // Ignore closed channel errors
    }
  }

  private closeSocket(): void {
    if (this.ws) {
      try {
        this.ws.close(1000, "client disconnect");
      } catch {
        // Ignore
      }
      this.ws = null;
    }
  }

  private clearTimers(): void {
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    if (this.leaderHeartbeatTimer) clearInterval(this.leaderHeartbeatTimer);
    if (this.leaderCheckTimer) clearInterval(this.leaderCheckTimer);
    if (this.hiddenGraceTimer) clearTimeout(this.hiddenGraceTimer);
    this.reconnectTimer = null;
    this.leaderHeartbeatTimer = null;
    this.leaderCheckTimer = null;
    this.hiddenGraceTimer = null;
  }
}
