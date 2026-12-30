"use client";

import React, { useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import {
  ArrowLeftRight,
  Edit2,
  RefreshCw,
  Search,
  Trash2,
  Upload,
  UserPlus,
  X,
} from "lucide-react";
import { useAuth } from "@/providers/auth-provider";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import { useTransferFestOwnership } from "@/hooks/fests/use-fests";
import { useFestGroups } from "@/hooks/fests/use-fest-roles";
import {
  useAddFestMember,
  useBulkAddFestMembers,
  useFestMembers,
  useRemoveFestMember,
  useUpdateFestMemberRoles,
} from "@/hooks/fests/use-fest-members";
import { apiErrorMessage } from "@/lib/utils";
import type { MemberResponse } from "@/types/fests";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { AdminTablePageSkeleton, Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  AddMemberDialog,
  BulkAddMembersDialog,
  EditMemberRolesDialog,
  RemoveMemberDialog,
  TransferOwnershipDialog,
} from "@/components/fests/member-dialogs";

function MembersTableSkeleton() {
  return (
    <div className="w-full overflow-x-auto font-sans">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Member</TableHead>
            <TableHead>Roles</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="hidden lg:table-cell">Added</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {Array.from({ length: 5 }).map((_, i) => (
            <TableRow key={i}>
              <TableCell>
                <div className="space-y-1.5">
                  <Skeleton className="h-3.5 w-32" />
                  <Skeleton className="h-3 w-44" />
                </div>
              </TableCell>
              <TableCell>
                <Skeleton className="h-5 w-20 rounded-full" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-5 w-16 rounded-full" />
              </TableCell>
              <TableCell className="hidden lg:table-cell">
                <Skeleton className="h-3.5 w-24" />
              </TableCell>
              <TableCell className="text-right">
                <div className="inline-flex items-center gap-1">
                  <Skeleton className="h-8 w-8 rounded-[8px]" />
                  <Skeleton className="h-8 w-8 rounded-[8px]" />
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}

function isMemberOwner(member: MemberResponse): boolean {
  return member.groups.some((g) => g.is_system && g.name === "owner");
}

function getRoleBadgeVariant(
  name: string,
  isSystem: boolean,
  isOrganiser: boolean
): "blue" | "emerald" | "subtle" {
  if (isSystem && name === "owner") return "blue";
  if (isOrganiser) return "emerald";
  return "subtle";
}

export default function MembersPageClient() {
  const router = useRouter();
  const toast = useToast();
  const { user } = useAuth();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    isOwner,
    canManageMembers,
  } = useFestWorkspace();

  // Route guard: redirect members without fest.members.manage to workspace overview
  useEffect(() => {
    if (!workspaceLoading && fest && !canManageMembers) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canManageMembers, slug, router]);

  const {
    data: members = [],
    isLoading: membersLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useFestMembers(slug, {
    enabled: Boolean(fest) && canManageMembers,
  });

  const { data: groups = [] } = useFestGroups(slug, {
    enabled: Boolean(fest) && canManageMembers,
  });

  const addMember = useAddFestMember(slug);
  const bulkAddMembers = useBulkAddFestMembers(slug);
  const updateMemberRoles = useUpdateFestMemberRoles(slug);
  const removeMember = useRemoveFestMember(slug);
  const transferOwnership = useTransferFestOwnership(slug);

  const [searchQuery, setSearchQuery] = useState("");
  const [groupFilter, setGroupFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<"" | "active" | "pending">("");

  const [addOpen, setAddOpen] = useState(false);
  const [bulkOpen, setBulkOpen] = useState(false);
  const [editingMember, setEditingMember] = useState<MemberResponse | null>(null);
  const [removingMember, setRemovingMember] = useState<MemberResponse | null>(null);
  const [transferTarget, setTransferTarget] = useState<MemberResponse | null>(null);

  const metrics = useMemo(() => {
    const total = members.length;
    const pending = members.filter((m) => m.pending).length;
    const active = total - pending;
    return { total, active, pending };
  }, [members]);

  const filteredMembers = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return members.filter((m) => {
      if (statusFilter === "active" && m.pending) return false;
      if (statusFilter === "pending" && !m.pending) return false;
      if (groupFilter && !m.groups.some((g) => g.id === groupFilter)) {
        return false;
      }
      if (q) {
        const nameMatch = (m.name ?? "").toLowerCase().includes(q);
        const emailMatch = m.email.toLowerCase().includes(q);
        const groupMatch = m.groups.some((g) =>
          g.name.toLowerCase().includes(q)
        );
        if (!nameMatch && !emailMatch && !groupMatch) return false;
      }
      return true;
    });
  }, [members, searchQuery, groupFilter, statusFilter]);

  if (workspaceLoading || !fest || !canManageMembers) {
    return <AdminTablePageSkeleton showMetrics />;
  }

  const handleAddMember = async (payload: Parameters<typeof addMember.mutateAsync>[0]) => {
    const created = await addMember.mutateAsync(payload);
    toast.success(`Added ${created.email}`, "Member added");
  };

  const handleUpdateRoles = async (memberId: string, roleIds: string[]) => {
    await updateMemberRoles.mutateAsync({
      memberId,
      payload: { role_ids: roleIds },
    });
    toast.success("Member roles updated.", "Roles updated");
  };

  const handleRemoveMember = async (member: MemberResponse) => {
    try {
      await removeMember.mutateAsync(member.id);
      toast.info(`Removed ${member.email}`, "Member removed");
      setRemovingMember(null);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to remove member."), "Error");
    }
  };

  const handleTransferOwnership = async (member: MemberResponse) => {
    await transferOwnership.mutateAsync({ member_id: member.id });
    toast.success(
      `Ownership transferred to ${member.name || member.email}.`,
      "Ownership transferred"
    );
  };

  const hasActiveFilters = Boolean(searchQuery.trim() || groupFilter || statusFilter);

  return (
    <div className="space-y-6 font-sans">
      {/* Header */}
      <header className="flex flex-col md:flex-row md:items-center justify-between gap-4">
        <div>
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
              Members
            </h1>
            <Badge variant="subtle" size="sm">
              {metrics.total} {metrics.total === 1 ? "member" : "members"}
            </Badge>
            {metrics.pending > 0 && (
              <Badge variant="amber" size="sm">
                {metrics.pending} pending
              </Badge>
            )}
          </div>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Manage team members, roles, and pending invites for {fest.name}.
          </p>
        </div>

        {/* Action Toolbar — conditionally rendered for fest.members.manage */}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            onClick={() => refetch()}
            disabled={isFetching}
            className="h-9 px-3 text-xs gap-1.5"
            title="Refresh members"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${isFetching ? "animate-spin" : ""}`}
            />
            <span className="hidden sm:inline">Refresh</span>
          </Button>

          {canManageMembers && (
            <>
              <Button
                variant="outline"
                size="sm"
                className="h-9 px-3 text-xs gap-1.5"
                onClick={() => setBulkOpen(true)}
              >
                <Upload className="h-3.5 w-3.5" />
                <span>Bulk Add</span>
              </Button>

              <Button
                variant="primary"
                size="sm"
                className="h-9 px-4 text-xs gap-1.5 font-semibold"
                onClick={() => setAddOpen(true)}
              >
                <UserPlus className="h-3.5 w-3.5" />
                <span>Add Member</span>
              </Button>
            </>
          )}
        </div>
      </header>

      {/* Error State */}
      {isError && (
        <Alert variant="error" title="Could not load members">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Failed to fetch fest members.")}
            </span>
            <Button
              variant="outline"
              size="sm"
              onClick={() => refetch()}
              className="h-8 px-3 text-xs shrink-0"
            >
              Try again
            </Button>
          </div>
        </Alert>
      )}

      {/* Primary Surface: Filters + Members Table */}
      <div className="bg-[var(--card-solid)] border border-[var(--card-line)] rounded-[16px] p-4 sm:p-5 space-y-4">
        {members.length > 0 && (
          <div className="flex flex-col sm:flex-row sm:items-center gap-3">
            <div className="relative flex-1 max-w-md">
              <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
              <Input
                placeholder="Search by name, email, or role..."
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                className="pl-9 pr-8 text-xs h-9"
              />
              {searchQuery && (
                <button
                  type="button"
                  onClick={() => setSearchQuery("")}
                  aria-label="Clear search"
                  className="absolute right-2.5 top-1/2 -translate-y-1/2 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] cursor-pointer"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="w-36">
                <Select
                  aria-label="Filter by role"
                  value={groupFilter}
                  onChange={(e) => setGroupFilter(e.target.value)}
                  className="h-9 text-xs"
                  options={[
                    { value: "", label: "All roles" },
                    ...groups.map((g) => ({
                      value: g.id,
                      label:
                        g.name.charAt(0).toUpperCase() + g.name.slice(1),
                    })),
                  ]}
                />
              </div>

              <div className="w-32">
                <Select
                  aria-label="Filter by status"
                  value={statusFilter}
                  onChange={(e) =>
                    setStatusFilter(
                      e.target.value as "" | "active" | "pending"
                    )
                  }
                  className="h-9 text-xs"
                  options={[
                    { value: "", label: "All statuses" },
                    { value: "active", label: "Active" },
                    { value: "pending", label: "Pending" },
                  ]}
                />
              </div>

              {hasActiveFilters && (
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setSearchQuery("");
                    setGroupFilter("");
                    setStatusFilter("");
                  }}
                  className="h-9 px-2.5 text-xs text-[var(--ink-secondary)]"
                >
                  Reset
                </Button>
              )}
            </div>
          </div>
        )}

        {membersLoading && members.length === 0 ? (
          <MembersTableSkeleton />
        ) : members.length === 0 ? (
          <EmptyState
            title="No members yet"
            description="Invite teammates individually or import a CSV list."
            action={
              canManageMembers ? (
                <Button
                  variant="primary"
                  size="sm"
                  className="gap-1.5"
                  onClick={() => setAddOpen(true)}
                >
                  <UserPlus className="h-3.5 w-3.5" />
                  Add first member
                </Button>
              ) : undefined
            }
          />
        ) : filteredMembers.length === 0 ? (
          <EmptyState
            title="No matching members"
            description="Try adjusting your search or filters."
            action={
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setSearchQuery("");
                  setGroupFilter("");
                  setStatusFilter("");
                }}
              >
                Clear filters
              </Button>
            }
          />
        ) : (
          <div className="w-full overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Member</TableHead>
                  <TableHead>Roles</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead className="hidden lg:table-cell">Added</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredMembers.map((member) => {
                  const targetIsOwner = isMemberOwner(member);
                  const isSelf = Boolean(
                    user?.id && member.user_id === user.id
                  );
                  const canEditRoles = canManageMembers && !targetIsOwner;
                  const canRemove =
                    canManageMembers && !targetIsOwner && !isSelf;
                  const canTransfer =
                    isOwner &&
                    !targetIsOwner &&
                    !member.pending &&
                    Boolean(member.user_id);

                  return (
                    <TableRow key={member.id}>
                      {/* Member Identity */}
                      <TableCell>
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-semibold text-[var(--ink-primary)] truncate">
                              {member.name || member.email}
                            </span>
                            {isSelf && (
                              <Badge variant="subtle" size="sm">
                                You
                              </Badge>
                            )}
                          </div>
                          {member.name && (
                            <p className="text-xs text-[var(--ink-secondary)] truncate mt-0.5">
                              {member.email}
                            </p>
                          )}
                        </div>
                      </TableCell>

                      {/* Roles (no icons on role pills) */}
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5">
                          {member.groups.length === 0 ? (
                            <Badge variant="subtle" size="sm">
                              Member
                            </Badge>
                          ) : (
                            member.groups.map((g) => (
                              <Badge
                                key={g.id}
                                variant={getRoleBadgeVariant(
                                  g.name,
                                  g.is_system,
                                  g.is_organiser
                                )}
                                size="sm"
                                className="capitalize"
                              >
                                {g.name}
                              </Badge>
                            ))
                          )}
                        </div>
                      </TableCell>

                      {/* Status */}
                      <TableCell className="whitespace-nowrap">
                        {member.pending ? (
                          <Badge variant="amber" size="sm">
                            Pending
                          </Badge>
                        ) : (
                          <Badge variant="emerald" dot size="sm">
                            Active
                          </Badge>
                        )}
                      </TableCell>

                      {/* Added date */}
                      <TableCell className="hidden lg:table-cell text-xs tabular-nums text-[var(--ink-secondary)] whitespace-nowrap">
                        {new Date(member.created_at).toLocaleDateString([], {
                          month: "short",
                          day: "numeric",
                          year: "numeric",
                        })}
                      </TableCell>

                      {/* Conditional Actions */}
                      <TableCell className="text-right whitespace-nowrap">
                        <div className="inline-flex items-center justify-end gap-1">
                          {canTransfer && (
                            <button
                              type="button"
                              aria-label={`Transfer ownership to ${member.email}`}
                              title="Transfer ownership"
                              onClick={() => setTransferTarget(member)}
                              className="flex h-8 w-8 items-center justify-center rounded-[8px] text-[var(--ink-tertiary)] hover:text-[var(--color-amber)] hover:bg-[var(--color-amber-dim)] transition-colors cursor-pointer"
                            >
                              <ArrowLeftRight className="h-3.5 w-3.5" />
                            </button>
                          )}

                          {canEditRoles && (
                            <button
                              type="button"
                              aria-label={`Edit roles for ${member.email}`}
                              title="Edit roles"
                              onClick={() => setEditingMember(member)}
                              className="flex h-8 w-8 items-center justify-center rounded-[8px] text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)] transition-colors cursor-pointer"
                            >
                              <Edit2 className="h-3.5 w-3.5" />
                            </button>
                          )}

                          {canRemove && (
                            <button
                              type="button"
                              aria-label={`Remove ${member.email}`}
                              title="Remove member"
                              onClick={() => setRemovingMember(member)}
                              className="flex h-8 w-8 items-center justify-center rounded-[8px] text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] transition-colors cursor-pointer"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          )}

                          {!canTransfer && !canEditRoles && !canRemove && (
                            <span className="text-xs text-[var(--ink-tertiary)] px-2">
                              —
                            </span>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </div>
        )}
      </div>

      {/* Dialogs */}
      <AddMemberDialog
        open={addOpen}
        onClose={() => setAddOpen(false)}
        groups={groups}
        onSubmit={handleAddMember}
        isPending={addMember.isPending}
      />

      <BulkAddMembersDialog
        open={bulkOpen}
        onClose={() => setBulkOpen(false)}
        groups={groups}
        onSubmit={(payload) => bulkAddMembers.mutateAsync(payload)}
        isPending={bulkAddMembers.isPending}
      />

      <EditMemberRolesDialog
        member={editingMember}
        groups={groups}
        onClose={() => setEditingMember(null)}
        onSubmit={handleUpdateRoles}
        isPending={updateMemberRoles.isPending}
      />

      <RemoveMemberDialog
        member={removingMember}
        onClose={() => setRemovingMember(null)}
        onConfirm={handleRemoveMember}
        isPending={removeMember.isPending}
      />

      <TransferOwnershipDialog
        member={transferTarget}
        festName={fest.name}
        onClose={() => setTransferTarget(null)}
        onConfirm={handleTransferOwnership}
        isPending={transferOwnership.isPending}
      />
    </div>
  );
}
