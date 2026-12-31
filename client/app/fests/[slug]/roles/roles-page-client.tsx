"use client";

import React, { useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import {
  Check,
  Lock,
  Plus,
  RefreshCw,
  Search,
  Shield,
  Trash2,
  X,
} from "lucide-react";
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
  GroupResponse,
  PermissionCategoryResponse,
} from "@/types/fests";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { AdminTablePageSkeleton, Skeleton } from "@/components/ui/skeleton";
import { DeleteRoleDialog } from "@/components/fests/role-dialogs";

function isOwnerRole(role: GroupResponse): boolean {
  return role.is_system && role.name.toLowerCase() === "owner";
}

function humanizePermKey(key: string): string {
  const parts = key.split(".");
  const tail = parts.length > 1 ? parts.slice(1) : parts;
  return tail
    .join(" ")
    .replace(/_/g, " ")
    .replace(/\b\w/g, (c) => c.toUpperCase());
}

function sortRoles(roles: GroupResponse[]): GroupResponse[] {
  return [...roles].sort((a, b) => {
    const aOwner = isOwnerRole(a) ? 0 : 1;
    const bOwner = isOwnerRole(b) ? 0 : 1;
    if (aOwner !== bOwner) return aOwner - bOwner;
    if (a.is_organiser !== b.is_organiser) return a.is_organiser ? -1 : 1;
    if (a.is_system !== b.is_system) return a.is_system ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}

function setsEqual(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  const setA = new Set(a);
  return b.every((item) => setA.has(item));
}

function RolesWorkspaceSkeleton() {
  return (
    <div className="grid grid-cols-1 lg:grid-cols-[260px_1fr] gap-5">
      <div className="rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] p-3 space-y-2">
        {Array.from({ length: 5 }).map((_, i) => (
          <Skeleton key={i} className="h-10 w-full rounded-[8px]" />
        ))}
      </div>
      <div className="rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5 space-y-4">
        <Skeleton className="h-7 w-48" />
        <Skeleton className="h-4 w-72" />
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 pt-2">
          {Array.from({ length: 6 }).map((_, i) => (
            <Skeleton key={i} className="h-14 w-full rounded-[10px]" />
          ))}
        </div>
      </div>
    </div>
  );
}

function RoleEditorPane({
  mode,
  role,
  categories,
  canEdit,
  canDelete,
  isSaving,
  onSaveCreate,
  onSaveUpdate,
  onCancelCreate,
  onDeleteRequest,
}: {
  mode: "create" | "view";
  role: GroupResponse | null;
  categories: PermissionCategoryResponse[];
  canEdit: boolean;
  canDelete: boolean;
  isSaving: boolean;
  onSaveCreate: (payload: {
    name: string;
    is_organiser: boolean;
    permissions: string[];
  }) => Promise<void>;
  onSaveUpdate: (
    roleId: string,
    payload: { name: string; is_organiser: boolean; permissions: string[] }
  ) => Promise<void>;
  onCancelCreate: () => void;
  onDeleteRequest: (role: GroupResponse) => void;
}) {
  const protectedOwner = mode === "view" && role ? isOwnerRole(role) : false;
  const editable = mode === "create" || (canEdit && !protectedOwner);

  const [name, setName] = useState(
    mode === "create" ? "" : (role?.name ?? "")
  );
  const [isOrganiser, setIsOrganiser] = useState(
    mode === "create" ? false : (role?.is_organiser ?? false)
  );
  const [selectedPerms, setSelectedPerms] = useState<string[]>(
    mode === "create" ? ["fest.read"] : (role?.permissions ?? [])
  );
  const [permSearch, setPermSearch] = useState("");
  const [error, setError] = useState<string | null>(null);

  const allKeys = useMemo(
    () => categories.flatMap((c) => c.permissions.map((p) => p.key)),
    [categories]
  );
  const selectedSet = useMemo(() => new Set(selectedPerms), [selectedPerms]);

  const isDirty = useMemo(() => {
    if (mode === "create") return true;
    if (!role) return false;
    return (
      name.trim() !== role.name ||
      isOrganiser !== role.is_organiser ||
      !setsEqual(selectedPerms, role.permissions)
    );
  }, [mode, role, name, isOrganiser, selectedPerms]);

  const filteredCategories = useMemo(() => {
    const q = permSearch.trim().toLowerCase();
    if (!q) return categories;
    return categories
      .map((cat) => ({
        ...cat,
        permissions: cat.permissions.filter(
          (p) =>
            p.key.toLowerCase().includes(q) ||
            p.description.toLowerCase().includes(q) ||
            cat.label.toLowerCase().includes(q)
        ),
      }))
      .filter((cat) => cat.permissions.length > 0);
  }, [categories, permSearch]);

  const togglePerm = (key: string) => {
    if (!editable || isSaving) return;
    setSelectedPerms((prev) =>
      prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key]
    );
  };

  const toggleCategory = (category: PermissionCategoryResponse) => {
    if (!editable || isSaving) return;
    const keys = category.permissions.map((p) => p.key);
    const allInCat = keys.every((k) => selectedSet.has(k));
    if (allInCat) {
      const removeSet = new Set(keys);
      setSelectedPerms((prev) => prev.filter((k) => !removeSet.has(k)));
    } else {
      setSelectedPerms((prev) => Array.from(new Set([...prev, ...keys])));
    }
  };

  const handleDiscard = () => {
    setError(null);
    if (mode === "create") {
      onCancelCreate();
      return;
    }
    if (role) {
      setName(role.name);
      setIsOrganiser(role.is_organiser);
      setSelectedPerms(role.permissions);
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editable) return;
    setError(null);

    const trimmedName = name.trim();
    if (trimmedName.length < 2 || trimmedName.length > 80) {
      setError("Role name must be between 2 and 80 characters.");
      return;
    }

    try {
      if (mode === "create") {
        await onSaveCreate({
          name: trimmedName,
          is_organiser: isOrganiser,
          permissions: selectedPerms,
        });
      } else if (role) {
        await onSaveUpdate(role.id, {
          name: trimmedName,
          is_organiser: isOrganiser,
          permissions: selectedPerms,
        });
      }
    } catch (err) {
      setError(
        apiErrorMessage(
          err,
          mode === "create"
            ? "Failed to create role."
            : "Failed to update role."
        )
      );
    }
  };

  return (
    <form
      onSubmit={handleSubmit}
      className="flex flex-col rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] font-sans lg:h-full lg:min-h-0 lg:overflow-hidden"
    >
      {/* Pane Header */}
      <div className="shrink-0 flex flex-col sm:flex-row sm:items-start justify-between gap-3 border-b border-[var(--card-line)] px-5 py-4">
        <div className="min-w-0 flex-1 space-y-2">
          {editable ? (
            <div className="max-w-sm">
              <Input
                label={mode === "create" ? "New role name *" : "Role name"}
                placeholder="e.g. Sponsorship Lead"
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  if (error) setError(null);
                }}
                disabled={isSaving}
                className="h-9 text-sm font-medium"
                autoFocus={mode === "create"}
              />
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-base font-semibold capitalize tracking-tight text-[var(--ink-primary)]">
                {role?.name}
              </h2>
              {protectedOwner && (
                <Badge variant="blue" size="sm" className="gap-1">
                  <Lock className="h-3 w-3" />
                  <span>Protected</span>
                </Badge>
              )}
              {role?.is_system && !protectedOwner && (
                <Badge variant="subtle" size="sm">
                  System
                </Badge>
              )}
              {role?.is_organiser && (
                <Badge variant="emerald" size="sm">
                  Organiser
                </Badge>
              )}
            </div>
          )}

          {mode === "view" && role && editable && (
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge variant="subtle" size="sm">
                {role.is_system ? "System" : "Custom"}
              </Badge>
              <span className="text-[11px] text-[var(--ink-tertiary)] tabular-nums">
                {selectedPerms.length} of {allKeys.length} permissions enabled
              </span>
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2 shrink-0">
          {mode === "view" && role && canDelete && !protectedOwner && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={isSaving}
              onClick={() => onDeleteRequest(role)}
              className="h-8 px-2.5 text-xs text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] gap-1.5"
            >
              <Trash2 className="h-3.5 w-3.5" />
              <span>Delete</span>
            </Button>
          )}

          {editable && (mode === "create" || isDirty) && (
            <>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={isSaving}
                onClick={handleDiscard}
                className="h-8 px-3 text-xs"
              >
                {mode === "create" ? "Cancel" : "Discard"}
              </Button>
              <Button
                type="submit"
                variant="primary"
                size="sm"
                isLoading={isSaving}
                className="h-8 px-3.5 text-xs font-semibold"
              >
                {mode === "create" ? "Create role" : "Save changes"}
              </Button>
            </>
          )}
        </div>
      </div>

      {/* Pane Body */}
      <div className="p-5 space-y-4 lg:flex lg:flex-1 lg:min-h-0 lg:flex-col lg:overflow-hidden">
        {error && (
          <Alert
            variant="error"
            title={
              mode === "create"
                ? "Could not create role"
                : "Could not save role"
            }
          >
            {error}
          </Alert>
        )}

        {protectedOwner ? (
          <div className="flex items-start gap-3 rounded-[12px] border border-[var(--color-blue-border)] bg-[var(--color-blue-dim)]/50 p-4">
            <Shield className="h-4 w-4 shrink-0 text-[var(--color-blue)] mt-0.5" />
            <div className="text-xs space-y-1">
              <p className="font-semibold text-[var(--ink-primary)]">
                Full workspace access
              </p>
              <p className="text-[var(--ink-secondary)]">
                The Owner role automatically holds every permission and cannot
                be edited or deleted. Transfer ownership from the Members page
                to change owners.
              </p>
            </div>
          </div>
        ) : (
          <>
            {/* Organiser Toggle */}
            <label
              className={`shrink-0 flex items-start justify-between gap-3 rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-3.5 py-3 ${
                editable ? "cursor-pointer" : "opacity-80"
              }`}
            >
              <div className="min-w-0">
                <p className="text-xs font-semibold text-[var(--ink-primary)]">
                  Core organiser role
                </p>
                <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
                  Members with this role are treated as part of the core fest
                  organising team.
                </p>
              </div>
              <input
                type="checkbox"
                checked={isOrganiser}
                onChange={(e) => setIsOrganiser(e.target.checked)}
                disabled={!editable || isSaving}
                className="mt-0.5 h-4 w-4 shrink-0 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
              />
            </label>

            {/* Permissions Header + Search */}
            <div className="space-y-3 lg:flex lg:flex-1 lg:min-h-0 lg:flex-col lg:overflow-hidden">
              <div className="shrink-0 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                <div className="flex items-center gap-2">
                  <h3 className="text-xs font-semibold text-[var(--ink-primary)]">
                    Permissions
                  </h3>
                  <span className="rounded-full bg-[var(--card-solid-subtle)] px-2 py-0.5 text-[11px] font-medium tabular-nums text-[var(--ink-secondary)]">
                    {selectedPerms.length}/{allKeys.length}
                  </span>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  {categories.length > 0 && (
                    <div className="relative w-full sm:w-52">
                      <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--ink-tertiary)]" />
                      <input
                        type="text"
                        placeholder="Filter permissions..."
                        value={permSearch}
                        onChange={(e) => setPermSearch(e.target.value)}
                        className="h-8 w-full rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid)] pl-8 pr-7 text-xs text-[var(--ink-primary)] placeholder:text-[var(--ink-tertiary)] focus:border-[var(--color-blue)] focus:outline-none"
                      />
                      {permSearch && (
                        <button
                          type="button"
                          onClick={() => setPermSearch("")}
                          aria-label="Clear permission filter"
                          className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] cursor-pointer"
                        >
                          <X className="h-3 w-3" />
                        </button>
                      )}
                    </div>
                  )}

                  {editable && allKeys.length > 0 && (
                    <div className="flex items-center gap-1.5 text-[11px]">
                      <button
                        type="button"
                        disabled={isSaving}
                        onClick={() => setSelectedPerms(allKeys)}
                        className="font-medium text-[var(--color-blue)] hover:underline cursor-pointer disabled:opacity-50"
                      >
                        Select all
                      </button>
                      <span className="text-[var(--ink-tertiary)]">·</span>
                      <button
                        type="button"
                        disabled={isSaving}
                        onClick={() => setSelectedPerms([])}
                        className="text-[var(--ink-secondary)] hover:text-[var(--ink-primary)] hover:underline cursor-pointer disabled:opacity-50"
                      >
                        Clear
                      </button>
                    </div>
                  )}
                </div>
              </div>

              {/* Categorized Permission Grid */}
              {filteredCategories.length === 0 ? (
                <div className="rounded-[10px] border border-dashed border-[var(--card-line)] py-8 text-center text-xs text-[var(--ink-tertiary)]">
                  No permissions matched &ldquo;{permSearch}&rdquo;.
                </div>
              ) : (
                <div className="space-y-4 lg:flex-1 lg:min-h-0 lg:overflow-y-auto lg:pr-1.5">
                  {filteredCategories.map((category) => {
                    const catKeys = category.permissions.map((p) => p.key);
                    const selectedInCat = catKeys.filter((k) =>
                      selectedSet.has(k)
                    ).length;
                    const allInCat =
                      catKeys.length > 0 && selectedInCat === catKeys.length;

                    return (
                      <div key={category.key} className="space-y-2">
                        <div className="flex items-center justify-between gap-2 pb-1 border-b border-[var(--card-line)]">
                          <div className="flex items-center gap-2">
                            <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink-secondary)]">
                              {category.label}
                            </span>
                            <span className="text-[11px] tabular-nums text-[var(--ink-tertiary)]">
                              {selectedInCat}/{catKeys.length}
                            </span>
                          </div>
                          {editable && (
                            <button
                              type="button"
                              disabled={isSaving}
                              onClick={() => toggleCategory(category)}
                              className="text-[11px] font-medium text-[var(--color-blue)] hover:underline cursor-pointer disabled:opacity-50"
                            >
                              {allInCat ? "Clear all" : "Enable all"}
                            </button>
                          )}
                        </div>

                        <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
                          {category.permissions.map((perm) => {
                            const checked = selectedSet.has(perm.key);
                            return (
                              <button
                                key={perm.key}
                                type="button"
                                disabled={!editable || isSaving}
                                onClick={() => togglePerm(perm.key)}
                                title={perm.description}
                                className={`flex items-start gap-2.5 rounded-[10px] border px-3 py-2.5 text-left transition-colors ${
                                  editable
                                    ? "cursor-pointer"
                                    : "cursor-default"
                                } ${
                                  checked
                                    ? "border-[var(--color-blue)]/45 bg-[var(--color-blue)]/[0.06]"
                                    : "border-[var(--card-line)] bg-[var(--card-solid)] hover:border-[var(--ink-tertiary)]/50"
                                } disabled:opacity-75`}
                              >
                                <span
                                  className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors ${
                                    checked
                                      ? "border-[var(--color-blue)] bg-[var(--color-blue)] text-white"
                                      : "border-[var(--card-line)] bg-[var(--card-solid-subtle)]"
                                  }`}
                                >
                                  {checked && <Check className="h-3 w-3" />}
                                </span>
                                <div className="min-w-0 flex-1">
                                  <div className="flex items-baseline justify-between gap-2">
                                    <span className="text-xs font-medium text-[var(--ink-primary)] truncate">
                                      {humanizePermKey(perm.key)}
                                    </span>
                                  </div>
                                  <p className="text-[11px] leading-snug text-[var(--ink-secondary)] mt-0.5 line-clamp-2">
                                    {perm.description}
                                  </p>
                                  <p className="font-mono text-[10px] text-[var(--ink-tertiary)] mt-1 truncate">
                                    {perm.key}
                                  </p>
                                </div>
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </>
        )}
      </div>
    </form>
  );
}

export default function RolesPageClient() {
  const router = useRouter();
  const toast = useToast();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canReadRoles,
    canCreateRoles,
    canUpdateRoles,
    canDeleteRoles,
  } = useFestWorkspace();

  useEffect(() => {
    if (!workspaceLoading && fest && !canReadRoles) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canReadRoles, slug, router]);

  const {
    data: roles = [],
    isLoading: rolesLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useFestRoles(slug, {
    enabled: Boolean(fest) && canReadRoles,
  });

  const { data: categories = [] } = useFestPermissions(slug, {
    enabled: Boolean(fest) && canReadRoles,
  });

  const createRole = useCreateFestRole(slug);
  const updateRole = useUpdateFestRole(slug);
  const deleteRole = useDeleteFestRole(slug);

  const [roleSearch, setRoleSearch] = useState("");
  const [selectedRoleId, setSelectedRoleId] = useState<string | null>(null);
  const [isCreating, setIsCreating] = useState(false);
  const [deletingRole, setDeletingRole] = useState<GroupResponse | null>(null);

  const sortedRoles = useMemo(() => sortRoles(roles), [roles]);

  const filteredRoles = useMemo(() => {
    const q = roleSearch.trim().toLowerCase();
    if (!q) return sortedRoles;
    return sortedRoles.filter((r) => r.name.toLowerCase().includes(q));
  }, [sortedRoles, roleSearch]);

  const activeRole = useMemo(() => {
    if (isCreating) return null;
    if (selectedRoleId) {
      const found = sortedRoles.find((r) => r.id === selectedRoleId);
      if (found) return found;
    }
    return sortedRoles[0] ?? null;
  }, [isCreating, selectedRoleId, sortedRoles]);

  if (workspaceLoading || !fest || !canReadRoles) {
    return <AdminTablePageSkeleton />;
  }

  const handleSaveCreate = async (payload: {
    name: string;
    is_organiser: boolean;
    permissions: string[];
  }) => {
    const created = await createRole.mutateAsync(payload);
    setIsCreating(false);
    setSelectedRoleId(created.id);
    toast.success(`Role "${created.name}" created.`, "Role created");
  };

  const handleSaveUpdate = async (
    roleId: string,
    payload: { name: string; is_organiser: boolean; permissions: string[] }
  ) => {
    const updated = await updateRole.mutateAsync({ roleId, payload });
    toast.success(`Role "${updated.name}" updated.`, "Role updated");
  };

  const handleDeleteRole = async (role: GroupResponse) => {
    await deleteRole.mutateAsync(role.id);
    if (selectedRoleId === role.id) {
      setSelectedRoleId(null);
    }
    toast.info(`Role "${role.name}" deleted.`, "Role deleted");
  };

  const totalPerms = categories.reduce(
    (sum, cat) => sum + cat.permissions.length,
    0
  );

  return (
    <div className="space-y-5 font-sans">
      {/* Header */}
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Roles
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Select a role to view or edit its permissions for {fest.name}.
          </p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <Button
            variant="ghost"
            size="icon"
            onClick={() => refetch()}
            disabled={isFetching}
            aria-label="Refresh roles"
            title="Refresh roles"
            className="h-9 w-9"
          >
            <RefreshCw
              className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`}
            />
          </Button>

          {canCreateRoles && (
            <Button
              variant="primary"
              size="sm"
              className="h-9 px-4 text-xs gap-1.5 font-semibold"
              onClick={() => {
                setIsCreating(true);
                setSelectedRoleId(null);
              }}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>New role</span>
            </Button>
          )}
        </div>
      </header>

      {/* Error State */}
      {isError && (
        <Alert variant="error" title="Could not load roles">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>{apiErrorMessage(error, "Failed to fetch fest roles.")}</span>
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

      {rolesLoading && roles.length === 0 ? (
        <RolesWorkspaceSkeleton />
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-[260px_1fr] gap-5 items-stretch lg:h-[calc(100vh-11rem)] lg:min-h-[480px]">
          {/* Left Rail: Role List */}
          <aside className="rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] p-2.5 space-y-2 lg:flex lg:flex-col lg:min-h-0 lg:overflow-hidden">
            {sortedRoles.length > 5 && (
              <div className="relative px-0.5 pt-0.5">
                <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--ink-tertiary)]" />
                <input
                  type="text"
                  placeholder="Find role..."
                  value={roleSearch}
                  onChange={(e) => setRoleSearch(e.target.value)}
                  className="h-8 w-full rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] pl-8 pr-7 text-xs text-[var(--ink-primary)] placeholder:text-[var(--ink-tertiary)] focus:border-[var(--color-blue)] focus:outline-none"
                />
                {roleSearch && (
                  <button
                    type="button"
                    onClick={() => setRoleSearch("")}
                    aria-label="Clear role search"
                    className="absolute right-2.5 top-1/2 -translate-y-1/2 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)] cursor-pointer"
                  >
                    <X className="h-3 w-3" />
                  </button>
                )}
              </div>
            )}

            <div className="space-y-0.5 lg:flex-1 lg:min-h-0 lg:overflow-y-auto">
              {isCreating && (
                <div className="flex items-center justify-between gap-2 rounded-[8px] bg-[var(--color-blue-dim)] px-3 py-2 text-xs font-semibold text-[var(--color-blue)]">
                  <span className="truncate">New role</span>
                  <span className="text-[10px] uppercase tracking-wider opacity-80">
                    Draft
                  </span>
                </div>
              )}

              {filteredRoles.length === 0 ? (
                <p className="px-3 py-6 text-center text-xs text-[var(--ink-tertiary)]">
                  No roles found.
                </p>
              ) : (
                filteredRoles.map((role) => {
                  const selected = !isCreating && activeRole?.id === role.id;
                  const owner = isOwnerRole(role);
                  return (
                    <button
                      key={role.id}
                      type="button"
                      onClick={() => {
                        setIsCreating(false);
                        setSelectedRoleId(role.id);
                      }}
                      className={`w-full flex items-center justify-between gap-2 rounded-[8px] px-3 py-2 text-left transition-colors cursor-pointer ${
                        selected
                          ? "bg-[var(--card-solid-subtle)] text-[var(--ink-primary)] font-semibold"
                          : "text-[var(--ink-secondary)] hover:bg-[var(--card-solid-subtle)]/60 hover:text-[var(--ink-primary)] font-medium"
                      }`}
                    >
                      <span className="flex items-center gap-2 min-w-0">
                        <span
                          className={`h-2 w-2 shrink-0 rounded-full ${
                            owner
                              ? "bg-[var(--color-blue)]"
                              : role.is_organiser
                                ? "bg-[var(--color-emerald)]"
                                : "bg-[var(--ink-tertiary)]/60"
                          }`}
                        />
                        <span className="truncate capitalize text-xs">
                          {role.name}
                        </span>
                      </span>

                      <span className="shrink-0 text-[11px] tabular-nums text-[var(--ink-tertiary)]">
                        {owner
                          ? "All"
                          : totalPerms > 0
                            ? `${role.permissions.length}`
                            : role.permissions.length}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </aside>

          {/* Right Pane: Inline Role Inspector / Editor */}
          {isCreating ? (
            <RoleEditorPane
              key="create-new-role"
              mode="create"
              role={null}
              categories={categories}
              canEdit={canCreateRoles}
              canDelete={false}
              isSaving={createRole.isPending}
              onSaveCreate={handleSaveCreate}
              onSaveUpdate={handleSaveUpdate}
              onCancelCreate={() => setIsCreating(false)}
              onDeleteRequest={setDeletingRole}
            />
          ) : activeRole ? (
            <RoleEditorPane
              key={`${activeRole.id}-${activeRole.name}-${activeRole.is_organiser}-${activeRole.permissions.join(",")}`}
              mode="view"
              role={activeRole}
              categories={categories}
              canEdit={canUpdateRoles}
              canDelete={canDeleteRoles}
              isSaving={updateRole.isPending}
              onSaveCreate={handleSaveCreate}
              onSaveUpdate={handleSaveUpdate}
              onCancelCreate={() => setIsCreating(false)}
              onDeleteRequest={setDeletingRole}
            />
          ) : (
            <div className="rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] p-10 text-center space-y-3">
              <p className="text-sm font-semibold text-[var(--ink-primary)]">
                No roles yet
              </p>
              <p className="text-xs text-[var(--ink-secondary)]">
                Create a custom role to configure permissions for your team.
              </p>
              {canCreateRoles && (
                <Button
                  variant="primary"
                  size="sm"
                  className="gap-1.5"
                  onClick={() => setIsCreating(true)}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>Create role</span>
                </Button>
              )}
            </div>
          )}
        </div>
      )}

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
