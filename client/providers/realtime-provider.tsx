"use client";

import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useAuth } from "@/providers/auth-provider";
import { RealtimeClient } from "@/lib/realtime-client";
import type { WsConnectionState, WsEnvelope } from "@/types/realtime";

interface RealtimeContextType {
  state: WsConnectionState;
  subscribe: (
    topic: string,
    listener: (env: WsEnvelope) => void
  ) => () => void;
}

const RealtimeContext = createContext<RealtimeContextType | undefined>(
  undefined
);

export function RealtimeProvider({ children }: { children: React.ReactNode }) {
  const { isAuthenticated } = useAuth();
  const [client] = useState<RealtimeClient | null>(() =>
    typeof window !== "undefined" ? new RealtimeClient() : null
  );
  const [state, setState] = useState<WsConnectionState>("idle");

  useEffect(() => {
    if (!client) return;
    const unsub = client.onStateChange(setState);
    if (isAuthenticated) {
      client.start();
    } else {
      client.stop();
    }
    return () => {
      unsub();
      client.stop();
    };
  }, [client, isAuthenticated]);

  const subscribe = useCallback(
    (topic: string, listener: (env: WsEnvelope) => void) => {
      if (!client || !topic) return () => {};
      return client.subscribe(topic, listener);
    },
    [client]
  );

  const value = useMemo<RealtimeContextType>(
    () => ({ state, subscribe }),
    [state, subscribe]
  );

  return (
    <RealtimeContext.Provider value={value}>
      {children}
    </RealtimeContext.Provider>
  );
}

export function useRealtime() {
  const ctx = useContext(RealtimeContext);
  if (!ctx) {
    throw new Error("useRealtime must be used within a RealtimeProvider");
  }
  return ctx;
}

/**
 * Subscribes to a realtime topic while `topic` is non-empty and automatically unsubscribes on unmount.
 */
export function useRealtimeTopic(
  topic: string | null | undefined,
  onMessage: (env: WsEnvelope) => void
) {
  const { subscribe } = useRealtime();
  const handlerRef = useRef(onMessage);

  useEffect(() => {
    handlerRef.current = onMessage;
  }, [onMessage]);

  useEffect(() => {
    if (!topic) return;
    return subscribe(topic, (env) => handlerRef.current(env));
  }, [topic, subscribe]);
}
