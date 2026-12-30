"use client";

import React, { useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import {
  ArrowRight,
  Calendar,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { useAuth } from "@/providers/auth-provider";
import { useToast } from "@/providers/toast-provider";
import { useDeleteFest, useMyFests } from "@/hooks/use-fests";
import { resolveMediaUrl } from "@/lib/api-client";
import { getWorkspaceRoute } from "@/lib/oauth-callback";
import { apiErrorMessage } from "@/lib/utils";
import type { FestResponse, FestStatus, MyFestResponse } from "@/types/fests";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { CreateFestModal } from "@/components/fests/create-fest-modal";

function FestsTableSkeleton() {
  return (
    <div className="w-full overflow-x-auto font-sans">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Fest</TableHead>
            <TableHead className="hidden sm:table-cell">Slug</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Role</TableHead>
            <TableHead className="hidden lg:table-cell">Dates</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {Array.from({ length: 4 }).map((_, i) => (
            <TableRow key={i}>
              <TableCell>
                <div className="flex items-center gap-3">
                  <Skeleton className="h-9 w-9 shrink-0 rounded-[8px]" />
                  <div className="space-y-1.5">
                    <Skeleton className="h-3.5 w-36" />
                    <Skeleton className="h-3 w-28" />
                  </div>
                </div>
              </TableCell>
              <TableCell className="hidden sm:table-cell">
                <Skeleton className="h-3.5 w-28" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-5 w-16 rounded-full" />
              </TableCell>
              <TableCell>
                <Skeleton className="h-5 w-20 rounded-full" />
              </TableCell>
              <TableCell className="hidden lg:table-cell">
                <Skeleton className="h-3.5 w-24" />
              </TableCell>
              <TableCell className="text-right">
                <div className="inline-flex items-center gap-1.5">
                  <Skeleton className="h-8 w-16 rounded-[8px]" />
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}

function renderStatusBadge(status: FestStatus) {
  switch (status) {
    case "active":
      return (
        <Badge variant="emerald" dot size="sm" className="capitalize">
          {status}
        </Badge>
      );
    case "archived":
      return (
        <Badge variant="subtle" size="sm" className="capitalize">
          {status}
        </Badge>
      );
    default:
      return (
        <Badge variant="amber" size="sm" className="capitalize">
          {status}
        </Badge>
      );
  }
}

function renderRoleBadge(fest: MyFestResponse) {
  if (fest.is_owner) {
    return (
      <Badge variant="blue" size="sm" className="capitalize">
        Owner
      </Badge>
    );
  }
  if (fest.is_organiser) {
    return (
      <Badge variant="emerald" size="sm" className="capitalize">
        Organiser
      </Badge>
    );
  }
  const primaryGroup = fest.groups[0] || "Member";
  return (
    <Badge variant="subtle" size="sm" className="capitalize">
      {primaryGroup}
    </Badge>
  );
}

function formatDateRange(start: string | null, end: string | null): string {
  const fmt = (iso: string) =>
    new Date(iso).toLocaleDateString([], {
      month: "short",
      day: "numeric",
      year: "numeric",
    });
  if (start && end) return `${fmt(start)} – ${fmt(end)}`;
  if (start) return `From ${fmt(start)}`;
  if (end) return `Until ${fmt(end)}`;
  return "—";
}

export default function FestsPageClient() {
  const router = useRouter();
  const toast = useToast();
  const {
    user,
    isAuthenticated,
    currentWorkspace,
    setCurrentWorkspace,
  } = useAuth();

  const {
    data: fests = [],
    isLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useMyFests({ enabled: isAuthenticated });

  const deleteFestMutation = useDeleteFest();

  const [searchQuery, setSearchQuery] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [selectingSlug, setSelectingSlug] = useState<string | null>(null);
  const [deletingFest, setDeletingFest] = useState<MyFestResponse | null>(null);
  const [deleteConfirmName, setDeleteConfirmName] = useState("");

  const filteredFests = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return fests;
    return fests.filter(
      (item) =>
        item.name.toLowerCase().includes(q) ||
        item.slug.toLowerCase().includes(q)
    );
  }, [fests, searchQuery]);

  const activeFest = useMemo(
    () => fests.find((f) => f.slug === currentWorkspace) ?? null,
    [fests, currentWorkspace]
  );

  const handleOpenFest = async (slug: string) => {
    setSelectingSlug(slug);
    try {
      await setCurrentWorkspace(slug);
    } catch {
      // Non-blocking: still navigate into the chosen workspace
    } finally {
      setSelectingSlug(null);
      router.push(getWorkspaceRoute(slug));
    }
  };

  const handleCreatedComplete = async (fest: FestResponse) => {
    await handleOpenFest(fest.slug);
  };

  const handleConfirmDelete = async () => {
    if (!deletingFest || deleteConfirmName.trim() !== deletingFest.name) return;
    try {
      await deleteFestMutation.mutateAsync(deletingFest.slug);
      if (currentWorkspace === deletingFest.slug) {
        await setCurrentWorkspace(null).catch(() => undefined);
      }
      toast.info(`Fest "${deletingFest.name}" deleted.`, "Fest deleted");
      setDeletingFest(null);
      setDeleteConfirmName("");
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to delete fest."), "Error");
    }
  };

  return (
    <div className="space-y-6 font-sans">
      {/* Header */}
      <header className="flex flex-col md:flex-row md:items-center justify-between gap-4">
        <div>
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
              My Fests
            </h1>
            <Badge variant="subtle" size="sm">
              {fests.length} {fests.length === 1 ? "fest" : "fests"}
            </Badge>
            {activeFest && (
              <Badge variant="emerald" dot size="sm">
                Active: {activeFest.name}
              </Badge>
            )}
          </div>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Choose a fest to open its workspace, or create a new one.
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
            title="Refresh fests"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${isFetching ? "animate-spin" : ""}`}
            />
            <span className="hidden sm:inline">Refresh</span>
          </Button>

          <Button
            variant="primary"
            size="sm"
            className="h-9 px-4 text-xs gap-1.5 font-semibold"
            onClick={() => setCreateOpen(true)}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>Create fest</span>
          </Button>
        </div>
      </header>

      {/* Error State */}
      {isError && (
        <Alert variant="error" title="Could not load fests">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Failed to fetch your fests from the server.")}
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

      {/* Primary Surface: Search + Fests Table */}
      <div className="bg-[var(--card-solid)] border border-[var(--card-line)] rounded-[16px] p-4 sm:p-5 space-y-4">
        {fests.length > 0 && (
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
            <div className="relative flex-1 max-w-md">
              <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
              <Input
                placeholder="Search fests by name or slug..."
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

            {searchQuery.trim() && (
              <p className="text-xs text-[var(--ink-secondary)] tabular-nums">
                Showing {filteredFests.length} of {fests.length}{" "}
                {fests.length === 1 ? "fest" : "fests"}
              </p>
            )}
          </div>
        )}

        {isLoading && fests.length === 0 ? (
          <FestsTableSkeleton />
        ) : fests.length === 0 ? (
          <EmptyState
            title="No fests yet"
            description={
              user?.email
                ? `You are signed in as ${user.email}. Create your first fest or wait for a teammate to invite you.`
                : "Create your first fest to open a workspace."
            }
            action={
              <Button
                variant="primary"
                size="sm"
                className="gap-1.5"
                onClick={() => setCreateOpen(true)}
              >
                <Plus className="h-3.5 w-3.5" />
                Create your first fest
              </Button>
            }
          />
        ) : filteredFests.length === 0 ? (
          <EmptyState
            title="No matching fests"
            description={`No fests matched "${searchQuery}".`}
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
                  <TableHead>Fest</TableHead>
                  <TableHead className="hidden sm:table-cell">Slug</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Role</TableHead>
                  <TableHead className="hidden lg:table-cell">Dates</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredFests.map((item) => {
                  const isSelected = currentWorkspace === item.slug;
                  const canDelete =
                    item.is_owner || item.permissions.includes("fest.delete");
                  const logoSrc = resolveMediaUrl(item.logo_url);

                  return (
                    <TableRow
                      key={item.id}
                      onClick={() => void handleOpenFest(item.slug)}
                      className={`group cursor-pointer ${
                        isSelected ? "bg-[var(--card-solid-subtle)]" : ""
                      }`}
                    >
                      {/* Fest Identity */}
                      <TableCell>
                        <div className="flex items-center gap-3 min-w-0">
                          <div className="flex h-9 w-9 shrink-0 items-center justify-center overflow-hidden rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]">
                            {logoSrc ? (
                              // eslint-disable-next-line @next/next/no-img-element
                              <img
                                src={logoSrc}
                                alt={`${item.name} logo`}
                                className="h-full w-full object-cover"
                              />
                            ) : (
                              <Calendar className="h-4 w-4 text-[var(--ink-secondary)]" />
                            )}
                          </div>
                          <div className="min-w-0">
                            <div className="flex items-center gap-2">
                              <span className="text-sm font-semibold text-[var(--ink-primary)] truncate group-hover:text-[var(--color-blue)] transition-colors">
                                {item.name}
                              </span>
                              {isSelected && (
                                <Badge variant="emerald" dot size="sm">
                                  Active
                                </Badge>
                              )}
                            </div>
                            <p className="text-xs text-[var(--ink-tertiary)] sm:hidden font-mono mt-0.5 truncate">
                              {item.slug}
                            </p>
                          </div>
                        </div>
                      </TableCell>

                      {/* Slug */}
                      <TableCell className="hidden sm:table-cell font-mono text-xs text-[var(--ink-secondary)] whitespace-nowrap">
                        {item.slug}
                      </TableCell>

                      {/* Status */}
                      <TableCell className="whitespace-nowrap">
                        {renderStatusBadge(item.status)}
                      </TableCell>

                      {/* Role */}
                      <TableCell className="whitespace-nowrap">
                        {renderRoleBadge(item)}
                      </TableCell>

                      {/* Dates */}
                      <TableCell className="hidden lg:table-cell text-xs tabular-nums text-[var(--ink-secondary)] whitespace-nowrap">
                        {formatDateRange(item.start_date, item.end_date)}
                      </TableCell>

                      {/* Actions */}
                      <TableCell
                        className="text-right whitespace-nowrap"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="inline-flex items-center justify-end gap-1.5">
                          <Button
                            variant="outline"
                            size="sm"
                            type="button"
                            isLoading={selectingSlug === item.slug}
                            onClick={() => void handleOpenFest(item.slug)}
                            className="h-8 px-2.5 text-xs gap-1 font-medium"
                          >
                            <span>Open</span>
                            <ArrowRight className="h-3 w-3 text-[var(--ink-tertiary)] transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-[var(--ink-primary)]" />
                          </Button>

                          {canDelete && (
                            <button
                              type="button"
                              aria-label={`Delete ${item.name}`}
                              title="Delete fest"
                              className="flex h-8 w-8 items-center justify-center rounded-[8px] text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)] transition-colors cursor-pointer"
                              onClick={() => {
                                setDeleteConfirmName("");
                                setDeletingFest(item);
                              }}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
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

      {/* Step-wise Create Fest Modal */}
      <CreateFestModal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        onComplete={handleCreatedComplete}
      />

      {/* Delete Fest Confirmation Dialog */}
      <Dialog
        open={Boolean(deletingFest)}
        onClose={() => {
          if (deleteFestMutation.isPending) return;
          setDeletingFest(null);
          setDeleteConfirmName("");
        }}
        title="Delete Fest?"
        description={
          deletingFest
            ? `Permanently delete "${deletingFest.name}" and all of its members and settings.`
            : ""
        }
        footer={
          <div className="flex justify-end gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setDeletingFest(null);
                setDeleteConfirmName("");
              }}
              disabled={deleteFestMutation.isPending}
            >
              Cancel
            </Button>
            <Button
              variant="destructive"
              size="sm"
              onClick={handleConfirmDelete}
              disabled={
                !deletingFest ||
                deleteConfirmName.trim() !== deletingFest.name
              }
              isLoading={deleteFestMutation.isPending}
            >
              Delete Fest
            </Button>
          </div>
        }
      >
        <div className="space-y-3">
          <p className="text-xs text-[var(--ink-secondary)]">
            This action is permanent and cannot be undone. Type{" "}
            <span className="font-semibold text-[var(--ink-primary)] select-all">
              {deletingFest?.name}
            </span>{" "}
            to confirm.
          </p>
          <Input
            placeholder={deletingFest?.name ?? "Fest name"}
            value={deleteConfirmName}
            onChange={(e) => setDeleteConfirmName(e.target.value)}
            disabled={deleteFestMutation.isPending}
            autoComplete="off"
          />
        </div>
      </Dialog>
    </div>
  );
}
