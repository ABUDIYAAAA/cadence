"use client";

import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
} from "react";
import { useAuth } from "@/providers/auth-provider";
import { useMyFests } from "@/hooks/fests/use-fests";
import type { FestPermission, MyFestResponse } from "@/types/fests";

interface FestWorkspaceContextType {
  slug: string;
  fest: MyFestResponse | null;
  fests: MyFestResponse[];
  isLoading: boolean;
  isOwner: boolean;
  isOrganiser: boolean;
  groups: string[];
  permissions: string[];
  hasPermission: (perm: FestPermission) => boolean;
  canManageMembers: boolean;
  canManageRoles: boolean;
}

const FestWorkspaceContext = createContext<
  FestWorkspaceContextType | undefined
>(undefined);

export function FestWorkspaceProvider({
  slug,
  children,
}: {
  slug: string;
  children: React.ReactNode;
}) {
  const {
    isAuthenticated,
    isLoading: authLoading,
    currentWorkspace,
    setCurrentWorkspace,
  } = useAuth();

  const { data: fests = [], isLoading: festsLoading } = useMyFests({
    enabled: isAuthenticated,
  });

  const fest = useMemo(
    () => fests.find((item) => item.slug === slug) ?? null,
    [fests, slug]
  );

  // Keep synced current_workspace preference aligned when navigating directly to /fests/[slug]
  const syncedSlugRef = useRef<string | null>(null);
  useEffect(() => {
    if (!isAuthenticated || !fest) return;
    if (currentWorkspace === fest.slug) {
      syncedSlugRef.current = fest.slug;
      return;
    }
    if (syncedSlugRef.current === fest.slug) return;
    syncedSlugRef.current = fest.slug;
    void setCurrentWorkspace(fest.slug).catch(() => {
      syncedSlugRef.current = null;
    });
  }, [isAuthenticated, fest, currentWorkspace, setCurrentWorkspace]);

  const isOwner = Boolean(fest?.is_owner);
  const isOrganiser = Boolean(fest?.is_organiser);
  const groups = useMemo(() => fest?.groups ?? [], [fest?.groups]);
  const permissions = useMemo(
    () => fest?.permissions ?? [],
    [fest?.permissions]
  );

  const permissionSet = useMemo(() => new Set(permissions), [permissions]);

  const hasPermission = useCallback(
    (perm: FestPermission) => {
      if (!fest) return false;
      if (fest.is_owner) return true;
      return permissionSet.has(perm);
    },
    [fest, permissionSet]
  );

  const canManageMembers = hasPermission("fest.members.manage");
  const canManageRoles = hasPermission("fest.groups.manage");

  const value = useMemo<FestWorkspaceContextType>(
    () => ({
      slug,
      fest,
      fests,
      isLoading: authLoading || festsLoading,
      isOwner,
      isOrganiser,
      groups,
      permissions,
      hasPermission,
      canManageMembers,
      canManageRoles,
    }),
    [
      slug,
      fest,
      fests,
      authLoading,
      festsLoading,
      isOwner,
      isOrganiser,
      groups,
      permissions,
      hasPermission,
      canManageMembers,
      canManageRoles,
    ]
  );

  return (
    <FestWorkspaceContext.Provider value={value}>
      {children}
    </FestWorkspaceContext.Provider>
  );
}

export function useFestWorkspace() {
  const context = useContext(FestWorkspaceContext);
  if (!context) {
    throw new Error(
      "useFestWorkspace must be used within a FestWorkspaceProvider"
    );
  }
  return context;
}
