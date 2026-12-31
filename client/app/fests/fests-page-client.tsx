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
import { useDeleteFest, useMyFests } from "@/hooks/fests/use-fests";
import { resolveMediaUrl } from "@/lib/api-client";
import { getWorkspaceRoute } from "@/lib/oauth-callback";
import { apiErrorMessage } from "@/lib/utils";
import type { FestResponse, FestStatus, MyFestResponse } from "@/types/fests";
import { ActionMenu, type ActionMenuItem } from "@/components/ui/action-menu";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { CreateFestModal } from "@/components/fests/create-fest-modal";

type StatusFilter = "all" | FestStatus;

const STATUS_ORDER: Record<FestStatus, number> = {
  active: 0,
  draft: 1,
  archived: 2,
};

function getFestInitials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  if (words.length === 0) return "F";
  if (words.length === 1) return words[0].slice(0, 2).toUpperCase();
  return `${words[0][0]}${words[1][0]}`.toUpperCase();
}

function FestsGridSkeleton() {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
      {Array.from({ length: 6 }).map((_, i) => (
        <div
          key={i}
          className="rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] p-4 space-y-4"
        >
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-center gap-3 min-w-0">
              <Skeleton className="h-10 w-10 shrink-0 rounded-[10px]" />
              <div className="space-y-1.5 min-w-0">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-20" />
              </div>
            </div>
            <Skeleton className="h-7 w-7 rounded-[6px]" />
          </div>
          <div className="flex items-center gap-2">
            <Skeleton className="h-5 w-16 rounded-full" />
            <Skeleton className="h-5 w-16 rounded-full" />
          </div>
          <div className="pt-3 border-t border-[var(--card-line)] flex items-center justify-between">
            <Skeleton className="h-3.5 w-28" />
            <Skeleton className="h-3.5 w-12" />
          </div>
        </div>
      ))}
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
  return "No dates set";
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
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [createOpen, setCreateOpen] = useState(false);
  const [selectingSlug, setSelectingSlug] = useState<string | null>(null);
  const [deletingFest, setDeletingFest] = useState<MyFestResponse | null>(null);
  const [deleteConfirmName, setDeleteConfirmName] = useState("");

  const statusCounts = useMemo(() => {
    const counts: Record<StatusFilter, number> = {
      all: fests.length,
      active: 0,
      draft: 0,
      archived: 0,
    };
    for (const item of fests) {
      if (item.status in counts) {
        counts[item.status] += 1;
      }
    }
    return counts;
  }, [fests]);

  const showStatusFilters =
    fests.length > 1 &&
    [statusCounts.active, statusCounts.draft, statusCounts.archived].filter(
      (c) => c > 0
    ).length > 1;

  const filteredFests = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const list = fests.filter((item) => {
      if (statusFilter !== "all" && item.status !== statusFilter) {
        return false;
      }
      if (!q) return true;
      return (
        item.name.toLowerCase().includes(q) ||
        item.slug.toLowerCase().includes(q)
      );
    });

    return [...list].sort((a, b) => {
      const aCurrent = a.slug === currentWorkspace ? 0 : 1;
      const bCurrent = b.slug === currentWorkspace ? 0 : 1;
      if (aCurrent !== bCurrent) return aCurrent - bCurrent;

      const aOrder = STATUS_ORDER[a.status] ?? 9;
      const bOrder = STATUS_ORDER[b.status] ?? 9;
      if (aOrder !== bOrder) return aOrder - bOrder;

      return a.name.localeCompare(b.name);
    });
  }, [fests, searchQuery, statusFilter, currentWorkspace]);

  const handleOpenFest = async (slug: string) => {
    if (selectingSlug) return;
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

  const filterOptions: Array<{ key: StatusFilter; label: string }> = [
    { key: "all", label: "All" },
    { key: "active", label: "Active" },
    { key: "draft", label: "Draft" },
    { key: "archived", label: "Archived" },
  ];

  const hasActiveFilters = Boolean(searchQuery.trim()) || statusFilter !== "all";

  return (
    <div className="space-y-6 font-sans">
      {/* Header */}
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            My Fests
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Choose a fest to open its workspace, or create a new one.
          </p>
        </div>

        {/* Action Toolbar */}
        <div className="flex items-center gap-2 shrink-0">
          <Button
            variant="ghost"
            size="icon"
            onClick={() => refetch()}
            disabled={isFetching}
            aria-label="Refresh fests"
            title="Refresh fests"
            className="h-9 w-9"
          >
            <RefreshCw
              className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`}
            />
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

      {/* Search + Status Filters */}
      {fests.length > 0 && (
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div className="relative flex-1 max-w-sm">
            <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
            <Input
              placeholder="Search fests..."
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

          {showStatusFilters && (
            <div className="flex flex-wrap items-center gap-1.5">
              {filterOptions
                .filter((opt) => opt.key === "all" || statusCounts[opt.key] > 0)
                .map((opt) => {
                  const active = statusFilter === opt.key;
                  return (
                    <button
                      key={opt.key}
                      type="button"
                      onClick={() => setStatusFilter(opt.key)}
                      className={`inline-flex items-center gap-1.5 h-8 px-2.5 rounded-[8px] text-xs font-medium border transition-colors cursor-pointer ${
                        active
                          ? "bg-[var(--card-solid)] text-[var(--ink-primary)] border-[var(--ink-primary)]/20 shadow-[var(--shadow-card)]"
                          : "bg-transparent text-[var(--ink-secondary)] border-transparent hover:bg-[var(--card-solid-subtle)] hover:text-[var(--ink-primary)]"
                      }`}
                    >
                      <span>{opt.label}</span>
                      <span className="text-[11px] tabular-nums text-[var(--ink-tertiary)]">
                        {statusCounts[opt.key]}
                      </span>
                    </button>
                  );
                })}
            </div>
          )}
        </div>
      )}

      {/* Content */}
      {isLoading && fests.length === 0 ? (
        <FestsGridSkeleton />
      ) : fests.length === 0 ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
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
        </div>
      ) : filteredFests.length === 0 ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
          <EmptyState
            title="No matching fests"
            description={
              searchQuery.trim()
                ? `No fests matched "${searchQuery}".`
                : `No ${statusFilter} fests found.`
            }
            action={
              hasActiveFilters ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setSearchQuery("");
                    setStatusFilter("all");
                  }}
                >
                  Clear filters
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
          {filteredFests.map((item) => {
            const isCurrent = currentWorkspace === item.slug;
            const isOpening = selectingSlug === item.slug;
            const canDelete =
              item.is_owner || item.permissions.includes("fest.delete");
            const logoSrc = resolveMediaUrl(item.logo_url);

            const cardActions: ActionMenuItem[] = [
              {
                label: isOpening ? "Opening..." : "Open workspace",
                icon: ArrowRight,
                disabled: Boolean(selectingSlug),
                onClick: () => void handleOpenFest(item.slug),
              },
            ];
            if (canDelete) {
              cardActions.push({
                label: "Delete fest",
                icon: Trash2,
                variant: "danger",
                onClick: () => {
                  setDeleteConfirmName("");
                  setDeletingFest(item);
                },
              });
            }

            return (
              <div
                key={item.id}
                role="button"
                tabIndex={0}
                onClick={() => void handleOpenFest(item.slug)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    void handleOpenFest(item.slug);
                  }
                }}
                aria-busy={isOpening}
                className={`group flex flex-col justify-between rounded-[14px] border bg-[var(--card-solid)] p-4 shadow-[var(--shadow-card)] transition-[border-color,background-color,box-shadow,transform] duration-150 cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-blue)]/40 active:scale-[0.99] ${
                  isCurrent
                    ? "border-[var(--color-blue)]/40 bg-[var(--card-solid)]"
                    : "border-[var(--card-line)] hover:border-[var(--ink-tertiary)]/50 hover:bg-[var(--card-solid-subtle)]/40"
                } ${item.status === "archived" ? "opacity-80 hover:opacity-100" : ""}`}
              >
                <div className="space-y-3.5">
                  {/* Top row: Logo/Monogram + Name + Action Menu */}
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-3 min-w-0">
                      <div className="flex h-10 w-10 shrink-0 items-center justify-center overflow-hidden rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)] text-xs font-bold tracking-tight text-[var(--ink-primary)]">
                        {logoSrc ? (
                          // eslint-disable-next-line @next/next/no-img-element
                          <img
                            src={logoSrc}
                            alt={`${item.name} logo`}
                            className="h-full w-full object-cover"
                          />
                        ) : (
                          <span>{getFestInitials(item.name)}</span>
                        )}
                      </div>
                      <div className="min-w-0">
                        <h2 className="text-sm font-semibold tracking-tight text-[var(--ink-primary)] truncate group-hover:text-[var(--color-blue)] transition-colors">
                          {item.name}
                        </h2>
                        <p className="text-[11px] font-mono text-[var(--ink-tertiary)] truncate">
                          {item.slug}
                        </p>
                      </div>
                    </div>

                    <div
                      onClick={(e) => e.stopPropagation()}
                      onKeyDown={(e) => e.stopPropagation()}
                      className="shrink-0"
                    >
                      <ActionMenu
                        items={cardActions}
                        label={`Actions for ${item.name}`}
                      />
                    </div>
                  </div>

                  {/* Badges */}
                  <div className="flex flex-wrap items-center gap-1.5">
                    {renderStatusBadge(item.status)}
                    {renderRoleBadge(item)}
                    {isCurrent && (
                      <Badge variant="subtle" size="sm">
                        Current
                      </Badge>
                    )}
                  </div>
                </div>

                {/* Footer: Dates + Open Indicator */}
                <div className="mt-4 pt-3 border-t border-[var(--card-line)] flex items-center justify-between gap-2 text-xs text-[var(--ink-secondary)]">
                  <span className="inline-flex items-center gap-1.5 min-w-0 truncate tabular-nums">
                    <Calendar className="h-3.5 w-3.5 shrink-0 text-[var(--ink-tertiary)]" />
                    <span className="truncate">
                      {formatDateRange(item.start_date, item.end_date)}
                    </span>
                  </span>

                  <span className="inline-flex items-center gap-1 shrink-0 font-medium text-[var(--ink-tertiary)] group-hover:text-[var(--ink-primary)] transition-colors">
                    {isOpening ? (
                      <>
                        <Spinner size="sm" />
                        <span>Opening</span>
                      </>
                    ) : (
                      <>
                        <span>Open</span>
                        <ArrowRight className="h-3.5 w-3.5 transition-transform duration-150 group-hover:translate-x-0.5" />
                      </>
                    )}
                  </span>
                </div>
              </div>
            );
          })}
        </div>
      )}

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
