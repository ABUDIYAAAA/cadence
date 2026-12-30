"use client";

import React, { useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import { Edit2, Plus, RefreshCw, Search, Trash2, X } from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import {
  useCreateFestRole,
  useDeleteFestRole,
  useFestPermissions,
  useFestRoles,
  useUpdateFestRole,
} from "@/hooks/fests/use-fest-roles";
import { apiErrorMessage } from "@/lib/utils";
import type {
  CreateRoleRequest,
  GroupResponse,
  UpdateRoleRequest,
} from "@/types/fests";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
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
  DeleteRoleDialog,
  RoleFormDialog,
} from "@/components/fests/role-dialogs";

function RolesTableSkeleton() {
  return (
    <div className="w-full overflow-x-auto font-sans">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Role</TableHead>
            <TableHead>Type</TableHead>
            <TableHead>Permissions</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {Array.from({ length: 4 }).map((_, i) => (
            <TableRow key={i}>
              <TableCell>
                <Skeleton className="h-5 w-24 rounded-full" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-5 w-16 rounded-full" />
              </TableCell>
              <TableCell>
                <div className="flex gap-1.5">
                  <Skeleton className="h-5 w-20 rounded-full" />
                  <Skeleton className="h-5 w-24 rounded-full" />
                </div>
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

function getRolePillVariant(role: GroupResponse): "blue" | "emerald" | "subtle" {
  if (role.is_system && role.name === "owner") return "blue";
  if (role.is_organiser) return "emerald";
  return "subtle";
}

export default function RolesPageClient() {
  const router = useRouter();
  const toast = useToast();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canManageRoles,
  } = useFestWorkspace();

  // Route guard: redirect members without fest.groups.manage to workspace overview
  useEffect(() => {
    if (!workspaceLoading && fest && !canManageRoles) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canManageRoles, slug, router]);

  const {
    data: roles = [],
    isLoading: rolesLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useFestRoles(slug, {
    enabled: Boolean(fest) && canManageRoles,
  });

  const { data: permissions = [] } = useFestPermissions(slug, {
    enabled: Boolean(fest) && canManageRoles,
  });

  const createRole = useCreateFestRole(slug);
  const updateRole = useUpdateFestRole(slug);
  const deleteRole = useDeleteFestRole(slug);

  const [searchQuery, setSearchQuery] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [editingRole, setEditingRole] = useState<GroupResponse | null>(null);
  const [deletingRole, setDeletingRole] = useState<GroupResponse | null>(null);

  const permissionDescByKey = useMemo(
    () => new Map(permissions.map((p) => [p.key, p.description])),
    [permissions]
  );

  const filteredRoles = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return roles;
    return roles.filter(
      (r) =>
        r.name.toLowerCase().includes(q) ||
        r.permissions.some((p) => p.toLowerCase().includes(q))
    );
  }, [roles, searchQuery]);

  if (workspaceLoading || !fest || !canManageRoles) {
    return <AdminTablePageSkeleton />;
  }

  const handleCreateRole = async (payload: CreateRoleRequest) => {
    const created = await createRole.mutateAsync(payload);
    toast.success(`Role "${created.name}" created.`, "Role created");
  };

  const handleUpdateRole = async (
    roleId: string,
    payload: UpdateRoleRequest
  ) => {
    const updated = await updateRole.mutateAsync({ roleId, payload });
    toast.success(`Role "${updated.name}" updated.`, "Role updated");
  };

  const handleDeleteRole = async (role: GroupResponse) => {
    await deleteRole.mutateAsync(role.id);
    toast.info(`Role "${role.name}" deleted.`, "Role deleted");
  };

  return (
    <div className="space-y-6 font-sans">
      {/* Header */}
      <header className="flex flex-col md:flex-row md:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Roles
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Configure custom roles and permission sets for {fest.name}.
          </p>
        </div>

        {/* Action Toolbar */}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            onClick={() => refetch()}
            disabled={isFetching}
            className="h-9 px-3 text-xs gap-1.5"
            title="Refresh roles"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${isFetching ? "animate-spin" : ""}`}
            />
            <span className="hidden sm:inline">Refresh</span>
          </Button>

          {canManageRoles && (
            <Button
              variant="primary"
              size="sm"
              className="h-9 px-4 text-xs gap-1.5 font-semibold"
              onClick={() => setCreateOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>Create Role</span>
            </Button>
          )}
        </div>
      </header>

      {/* Error State */}
      {isError && (
        <Alert variant="error" title="Could not load roles">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Failed to fetch fest roles.")}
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

      {/* Primary Surface: Search + Roles Table */}
      <div className="bg-[var(--card-solid)] border border-[var(--card-line)] rounded-[16px] p-4 sm:p-5 space-y-4">
        {roles.length > 0 && (
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
            <div className="relative flex-1 max-w-md">
              <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
              <Input
                placeholder="Search roles by name or permission..."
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
          </div>
        )}

        {rolesLoading && roles.length === 0 ? (
          <RolesTableSkeleton />
        ) : roles.length === 0 ? (
          <EmptyState
            title="No roles found"
            description="Create a custom role to grant tailored permissions to teammates."
            action={
              canManageRoles ? (
                <Button
                  variant="primary"
                  size="sm"
                  className="gap-1.5"
                  onClick={() => setCreateOpen(true)}
                >
                  <Plus className="h-3.5 w-3.5" />
                  Create Role
                </Button>
              ) : undefined
            }
          />
        ) : filteredRoles.length === 0 ? (
          <EmptyState
            title="No matching roles"
            description={`No roles matched "${searchQuery}".`}
            action={
              <Button
                variant="outline"
                size="sm"
                onClick={() => setSearchQuery("")}
              >
                Clear search
              </Button>
            }
          />
        ) : (
          <div className="w-full overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Role</TableHead>
                  <TableHead>Type</TableHead>
                  <TableHead>Permissions</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredRoles.map((role) => {
                  const canModify = canManageRoles && !role.is_system;

                  return (
                    <TableRow key={role.id}>
                      {/* Role Name Pill (no icon) */}
                      <TableCell className="whitespace-nowrap">
                        <div className="flex items-center gap-2">
                          <Badge
                            variant={getRolePillVariant(role)}
                            size="sm"
                            className="capitalize"
                          >
                            {role.name}
                          </Badge>
                          {role.is_organiser && role.name !== "organiser" && (
                            <span className="text-[11px] text-[var(--ink-tertiary)]">
                              Organiser
                            </span>
                          )}
                        </div>
                      </TableCell>

                      {/* System vs Custom */}
                      <TableCell className="whitespace-nowrap">
                        <Badge variant="subtle" size="sm">
                          {role.is_system ? "System" : "Custom"}
                        </Badge>
                      </TableCell>

                      {/* Permissions */}
                      <TableCell>
                        {role.is_system && role.name === "owner" ? (
                          <span className="text-xs text-[var(--ink-secondary)]">
                            All permissions
                          </span>
                        ) : role.permissions.length === 0 ? (
                          <span className="text-xs text-[var(--ink-tertiary)]">
                            None
                          </span>
                        ) : (
                          <div className="flex flex-wrap gap-1.5">
                            {role.permissions.map((permKey) => (
                              <span
                                key={permKey}
                                title={
                                  permissionDescByKey.get(permKey) ?? permKey
                                }
                                className="inline-flex items-center rounded-[6px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] px-2 py-0.5 font-mono text-[11px] text-[var(--ink-secondary)]"
                              >
                                {permKey}
                              </span>
                            ))}
                          </div>
                        )}
                      </TableCell>

                      {/* Actions (Custom roles only) */}
                      <TableCell className="text-right whitespace-nowrap">
                        {canModify ? (
                          <div className="inline-flex items-center justify-end gap-1">
                            <button
                              type="button"
                              aria-label={`Edit ${role.name}`}
                              title="Edit role"
                              onClick={() => setEditingRole(role)}
                              className="flex h-8 w-8 items-center justify-center rounded-[8px] text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] hover:bg-[var(--card-solid-subtle)] transition-colors cursor-pointer"
                            >
                              <Edit2 className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              aria-label={`Delete ${role.name}`}
                              title="Delete role"
                              onClick={() => setDeletingRole(role)}
                              className="flex h-8 w-8 items-center justify-center rounded-[8px] text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] transition-colors cursor-pointer"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        ) : (
                          <span className="text-xs text-[var(--ink-tertiary)] px-2">
                            —
                          </span>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </div>
        )}
      </div>

      {/* Create Role Dialog */}
      <RoleFormDialog
        open={createOpen}
        mode="create"
        role={null}
        permissions={permissions}
        onClose={() => setCreateOpen(false)}
        onCreate={handleCreateRole}
        isPending={createRole.isPending}
      />

      {/* Edit Role Dialog */}
      <RoleFormDialog
        open={Boolean(editingRole)}
        mode="edit"
        role={editingRole}
        permissions={permissions}
        onClose={() => setEditingRole(null)}
        onUpdate={handleUpdateRole}
        isPending={updateRole.isPending}
      />

      {/* Delete Role Dialog */}
      <DeleteRoleDialog
        role={deletingRole}
        onClose={() => setDeletingRole(null)}
        onConfirm={handleDeleteRole}
        isPending={deleteRole.isPending}
      />
    </div>
  );
}
