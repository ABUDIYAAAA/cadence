"use client";

import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";
import { useRouter } from "next/navigation";
import {
  useCurrentUser,
  useLogout,
  useUpdatePreferences,
} from "@/hooks/use-auth";
import type {
  PreferencesResponse,
  ThemePreference,
  UserResponse,
} from "@/types/auth";

interface AuthContextType {
  user: UserResponse | null;
  preferences: PreferencesResponse;
  currentWorkspace: string | null;
  theme: ThemePreference;
  resolvedTheme: "light" | "dark";
  isLoading: boolean;
  isAuthenticated: boolean;
  isUpdatingPreferences: boolean;
  setTheme: (next: ThemePreference) => Promise<void>;
  toggleTheme: () => Promise<void>;
  setCurrentWorkspace: (slug: string | null) => Promise<void>;
  logout: () => Promise<void>;
  refetchUser: () => void;
}

const AuthContext = createContext<AuthContextType | undefined>(undefined);

const DEFAULT_PREFERENCES: PreferencesResponse = {
  theme: "system",
  current_workspace: null,
};

function readLocalTheme(): ThemePreference {
  if (typeof window === "undefined") return "system";
  try {
    const saved = localStorage.getItem("theme");
    if (saved === "light" || saved === "dark" || saved === "system") {
      return saved;
    }
  } catch {
    // Ignore storage errors
  }
  return "system";
}

function resolveThemeMode(pref: ThemePreference): "light" | "dark" {
  if (pref === "dark") return "dark";
  if (pref === "light") return "light";
  if (typeof window !== "undefined" && window.matchMedia) {
    return window.matchMedia("(prefers-color-scheme: dark)").matches
      ? "dark"
      : "light";
  }
  return "light";
}

function applyThemeToDOM(pref: ThemePreference): "light" | "dark" {
  const resolved = resolveThemeMode(pref);
  if (typeof document !== "undefined") {
    document.documentElement.classList.toggle("dark", resolved === "dark");
    document.documentElement.classList.toggle("light", resolved === "light");
  }
  try {
    localStorage.setItem("theme", pref);
  } catch {
    // Ignore storage errors
  }
  return resolved;
}

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const { data: userData, isLoading, isError, refetch } = useCurrentUser();
  const logoutMutation = useLogout();
  const updatePreferencesMutation = useUpdatePreferences();

  const user = isError ? null : (userData ?? null);
  const isAuthenticated = Boolean(user);

  const [localTheme, setLocalTheme] = useState<ThemePreference>(() =>
    readLocalTheme()
  );
  const [resolvedTheme, setResolvedTheme] = useState<"light" | "dark">("light");

  // Authoritative theme: server preference when authenticated, local preference otherwise.
  const theme: ThemePreference = user?.preferences?.theme ?? localTheme;

  // Apply theme to DOM and react to OS color-scheme changes when theme === "system".
  useEffect(() => {
    const nextResolved = applyThemeToDOM(theme);
    const frame = requestAnimationFrame(() => {
      setResolvedTheme(nextResolved);
    });

    if (theme !== "system" || typeof window === "undefined" || !window.matchMedia) {
      return () => cancelAnimationFrame(frame);
    }

    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const onChange = () => {
      setResolvedTheme(applyThemeToDOM("system"));
    };
    mq.addEventListener("change", onChange);
    return () => {
      cancelAnimationFrame(frame);
      mq.removeEventListener("change", onChange);
    };
  }, [theme]);

  const setTheme = useCallback(
    async (next: ThemePreference) => {
      setLocalTheme(next);
      setResolvedTheme(applyThemeToDOM(next));
      if (isAuthenticated) {
        try {
          await updatePreferencesMutation.mutateAsync({ theme: next });
        } catch {
          // Local theme already applied; server sync failure is non-blocking.
        }
      }
    },
    [isAuthenticated, updatePreferencesMutation]
  );

  const toggleTheme = useCallback(async () => {
    const next: ThemePreference = resolvedTheme === "dark" ? "light" : "dark";
    await setTheme(next);
  }, [resolvedTheme, setTheme]);

  const setCurrentWorkspace = useCallback(
    async (slug: string | null) => {
      if (!isAuthenticated) return;
      await updatePreferencesMutation.mutateAsync({
        current_workspace: slug?.trim() ?? "",
      });
    },
    [isAuthenticated, updatePreferencesMutation]
  );

  const handleLogout = useCallback(async () => {
    try {
      await logoutMutation.mutateAsync();
    } finally {
      router.push("/login");
    }
  }, [logoutMutation, router]);

  const refetchUser = useCallback(() => {
    refetch();
  }, [refetch]);

  const preferences = user?.preferences ?? DEFAULT_PREFERENCES;
  const currentWorkspace = preferences.current_workspace ?? null;

  const value = useMemo<AuthContextType>(
    () => ({
      user,
      preferences,
      currentWorkspace,
      theme,
      resolvedTheme,
      isLoading,
      isAuthenticated,
      isUpdatingPreferences: updatePreferencesMutation.isPending,
      setTheme,
      toggleTheme,
      setCurrentWorkspace,
      logout: handleLogout,
      refetchUser,
    }),
    [
      user,
      preferences,
      currentWorkspace,
      theme,
      resolvedTheme,
      isLoading,
      isAuthenticated,
      updatePreferencesMutation.isPending,
      setTheme,
      toggleTheme,
      setCurrentWorkspace,
      handleLogout,
      refetchUser,
    ]
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error("useAuth must be used within an AuthProvider");
  }
  return context;
}
