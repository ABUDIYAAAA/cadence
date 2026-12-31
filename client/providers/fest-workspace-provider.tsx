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
  canReadMembers: boolean;
  canAddMembers: boolean;
  canUpdateMembers: boolean;
  canRemoveMembers: boolean;
  canReadRoles: boolean;
  canCreateRoles: boolean;
  canUpdateRoles: boolean;
  canDeleteRoles: boolean;
  canReadEvents: boolean;
  canCreateEvents: boolean;
  canUpdateEvents: boolean;
  canDeleteEvents: boolean;
  canReadSponsors: boolean;
  canCreateSponsors: boolean;
  canUpdateSponsors: boolean;
  canDeleteSponsors: boolean;
  canReadAuditLogs: boolean;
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

  const canReadMembers = hasPermission("fest.members.read");
  const canAddMembers = hasPermission("fest.members.add");
  const canUpdateMembers = hasPermission("fest.members.update");
  const canRemoveMembers = hasPermission("fest.members.remove");
  const canReadRoles = hasPermission("fest.roles.read");
  const canCreateRoles = hasPermission("fest.roles.create");
  const canUpdateRoles = hasPermission("fest.roles.update");
  const canDeleteRoles = hasPermission("fest.roles.delete");
  const canReadEvents = hasPermission("fest.events.read");
  const canCreateEvents = hasPermission("fest.events.create");
  const canUpdateEvents = hasPermission("fest.events.update");
  const canDeleteEvents = hasPermission("fest.events.delete");
  const canReadSponsors = hasPermission("fest.sponsors.read");
  const canCreateSponsors = hasPermission("fest.sponsors.create");
  const canUpdateSponsors = hasPermission("fest.sponsors.update");
  const canDeleteSponsors = hasPermission("fest.sponsors.delete");
  const canReadAuditLogs = hasPermission("fest.audit.read");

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
      canReadMembers,
      canAddMembers,
      canUpdateMembers,
      canRemoveMembers,
      canReadRoles,
      canCreateRoles,
      canUpdateRoles,
      canDeleteRoles,
      canReadEvents,
      canCreateEvents,
      canUpdateEvents,
      canDeleteEvents,
      canReadSponsors,
      canCreateSponsors,
      canUpdateSponsors,
      canDeleteSponsors,
      canReadAuditLogs,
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
      canReadMembers,
      canAddMembers,
      canUpdateMembers,
      canRemoveMembers,
      canReadRoles,
      canCreateRoles,
      canUpdateRoles,
      canDeleteRoles,
      canReadEvents,
      canCreateEvents,
      canUpdateEvents,
      canDeleteEvents,
      canReadSponsors,
      canCreateSponsors,
      canUpdateSponsors,
      canDeleteSponsors,
      canReadAuditLogs,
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
