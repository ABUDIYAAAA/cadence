"use client";

import React, { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  ArrowRight,
  Calendar,
  MapPin,
  Plus,
  RefreshCw,
  Search,
  Users,
  X,
} from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import { useCreateEvent, useFestEvents } from "@/hooks/events/use-events";
import { resolveMediaUrl } from "@/lib/api-client";
import { apiErrorMessage } from "@/lib/utils";
import type {
  CreateEventRequest,
  EventResponse,
  EventStatus,
} from "@/types/events";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { AdminTablePageSkeleton, Skeleton } from "@/components/ui/skeleton";
import { CreateEventModal } from "@/components/fests/create-event-modal";

type StatusFilter = "all" | EventStatus;

const STATUS_ORDER: Record<EventStatus, number> = {
  published: 0,
  draft: 1,
  archived: 2,
};

function getInitials(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  if (words.length === 0) return "EV";
  if (words.length === 1) return words[0].slice(0, 2).toUpperCase();
  return `${words[0][0]}${words[1][0]}`.toUpperCase();
}

function renderStatusBadge(status: EventStatus) {
  switch (status) {
    case "published":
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

function formatDateTimeRange(startIso: string, endIso: string): string {
  const start = new Date(startIso);
  const end = new Date(endIso);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) return "—";

  const sameDay =
    start.getFullYear() === end.getFullYear() &&
    start.getMonth() === end.getMonth() &&
    start.getDate() === end.getDate();

  const dateFmt = (d: Date) =>
    d.toLocaleDateString([], { month: "short", day: "numeric" });
  const timeFmt = (d: Date) =>
    d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

  if (sameDay) {
    return `${dateFmt(start)}, ${timeFmt(start)} – ${timeFmt(end)}`;
  }
  return `${dateFmt(start)}, ${timeFmt(start)} – ${dateFmt(end)}`;
}

function EventsGridSkeleton() {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
      {Array.from({ length: 6 }).map((_, i) => (
        <div
          key={i}
          className="rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] overflow-hidden"
        >
          <Skeleton className="h-28 w-full rounded-none" />
          <div className="p-4 space-y-3">
            <Skeleton className="h-4 w-36" />
            <div className="flex gap-2">
              <Skeleton className="h-5 w-16 rounded-full" />
              <Skeleton className="h-5 w-14 rounded-full" />
            </div>
            <Skeleton className="h-3.5 w-40" />
          </div>
        </div>
      ))}
    </div>
  );
}

export default function EventsPageClient() {
  const router = useRouter();
  const toast = useToast();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canReadEvents,
    canCreateEvents,
  } = useFestWorkspace();

  useEffect(() => {
    if (!workspaceLoading && fest && !canReadEvents) {
      router.replace(`/fests/${encodeURIComponent(slug)}`);
    }
  }, [workspaceLoading, fest, canReadEvents, slug, router]);

  const {
    data: events = [],
    isLoading: eventsLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useFestEvents(slug, {
    enabled: Boolean(fest) && canReadEvents,
  });

  const createEvent = useCreateEvent(slug);

  const [searchQuery, setSearchQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [createOpen, setCreateOpen] = useState(false);

  const statusCounts = useMemo(() => {
    const counts: Record<StatusFilter, number> = {
      all: events.length,
      published: 0,
      draft: 0,
      archived: 0,
    };
    for (const ev of events) {
      if (ev.status in counts) {
        counts[ev.status] += 1;
      }
    }
    return counts;
  }, [events]);

  const showStatusFilters =
    events.length > 1 &&
    [statusCounts.published, statusCounts.draft, statusCounts.archived].filter(
      (c) => c > 0
    ).length > 1;

  const filteredEvents = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const list = events.filter((ev) => {
      if (statusFilter !== "all" && ev.status !== statusFilter) return false;
      if (!q) return true;
      return (
        ev.name.toLowerCase().includes(q) ||
        ev.slug.toLowerCase().includes(q) ||
        ev.venue.toLowerCase().includes(q)
      );
    });
    return [...list].sort((a, b) => {
      const aOrder = STATUS_ORDER[a.status] ?? 9;
      const bOrder = STATUS_ORDER[b.status] ?? 9;
      if (aOrder !== bOrder) return aOrder - bOrder;
      return (
        new Date(a.start_time).getTime() - new Date(b.start_time).getTime()
      );
    });
  }, [events, searchQuery, statusFilter]);

  if (workspaceLoading || !fest || !canReadEvents) {
    return <AdminTablePageSkeleton />;
  }

  const handleCreate = async (
    payload: CreateEventRequest
  ): Promise<EventResponse> => {
    const created = await createEvent.mutateAsync(payload);
    setCreateOpen(false);
    toast.success(`Event "${created.name}" created.`, "Event created");
    router.push(
      `/fests/${encodeURIComponent(slug)}/events/${encodeURIComponent(created.slug)}`
    );
    return created;
  };

  const filterOptions: Array<{ key: StatusFilter; label: string }> = [
    { key: "all", label: "All" },
    { key: "published", label: "Published" },
    { key: "draft", label: "Draft" },
    { key: "archived", label: "Archived" },
  ];

  return (
    <div className="space-y-6 font-sans">
      {/* Header */}
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Events
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Create and manage events for {fest.name}.
          </p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <Button
            variant="ghost"
            size="icon"
            onClick={() => refetch()}
            disabled={isFetching}
            aria-label="Refresh events"
            title="Refresh events"
            className="h-9 w-9"
          >
            <RefreshCw
              className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`}
            />
          </Button>

          {canCreateEvents && (
            <Button
              variant="primary"
              size="sm"
              className="h-9 px-4 text-xs gap-1.5 font-semibold"
              onClick={() => setCreateOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>Create event</span>
            </Button>
          )}
        </div>
      </header>

      {/* Error State */}
      {isError && (
        <Alert variant="error" title="Could not load events">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>
              {apiErrorMessage(error, "Failed to fetch fest events.")}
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
      {events.length > 0 && (
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div className="relative flex-1 max-w-sm">
            <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
            <Input
              placeholder="Search events..."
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

      {/* Grid */}
      {eventsLoading && events.length === 0 ? (
        <EventsGridSkeleton />
      ) : events.length === 0 ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
          <EmptyState
            title="No events yet"
            description="Create your first event with just a name, status, and timings — you can fill in the rest anytime."
            action={
              canCreateEvents ? (
                <Button
                  variant="primary"
                  size="sm"
                  className="gap-1.5"
                  onClick={() => setCreateOpen(true)}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>Create your first event</span>
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : filteredEvents.length === 0 ? (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
          <EmptyState
            title="No matching events"
            description={
              searchQuery.trim()
                ? `No events matched "${searchQuery}".`
                : `No ${statusFilter} events found.`
            }
            action={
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
            }
          />
        </div>
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
          {filteredEvents.map((ev) => {
            const bannerSrc = resolveMediaUrl(ev.banner_url);
            const href = `/fests/${encodeURIComponent(slug)}/events/${encodeURIComponent(ev.slug)}`;

            return (
              <Link
                key={ev.id}
                href={href}
                className={`group flex flex-col justify-between overflow-hidden rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] shadow-[var(--shadow-card)] transition-[border-color,background-color,transform] duration-150 hover:border-[var(--ink-tertiary)]/50 active:scale-[0.99] ${
                  ev.status === "archived" ? "opacity-80 hover:opacity-100" : ""
                }`}
              >
                {/* Banner / Subtle Header */}
                {bannerSrc ? (
                  <div className="h-28 w-full overflow-hidden border-b border-[var(--card-line)] bg-[var(--card-solid-subtle)]">
                    {/* eslint-disable-next-line @next/next/no-img-element */}
                    <img
                      src={bannerSrc}
                      alt={`${ev.name} banner`}
                      className="h-full w-full object-cover transition-transform duration-300 group-hover:scale-[1.03]"
                    />
                  </div>
                ) : (
                  <div className="flex h-20 items-center justify-between border-b border-[var(--card-line)] bg-[var(--card-solid-subtle)]/70 px-4">
                    <span className="flex h-10 w-10 items-center justify-center rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid)] text-xs font-bold text-[var(--ink-primary)]">
                      {getInitials(ev.name)}
                    </span>
                    {renderStatusBadge(ev.status)}
                  </div>
                )}

                <div className="flex flex-1 flex-col justify-between p-4 space-y-3">
                  <div className="space-y-2">
                    <div className="flex items-start justify-between gap-2">
                      <h2 className="text-sm font-semibold tracking-tight text-[var(--ink-primary)] truncate group-hover:text-[var(--color-blue)] transition-colors">
                        {ev.name}
                      </h2>
                      {bannerSrc && renderStatusBadge(ev.status)}
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant="subtle" size="sm" className="capitalize">
                        {ev.participation_mode}
                      </Badge>
                      {ev.max_capacity != null && (
                        <Badge variant="subtle" size="sm" className="gap-1">
                          <Users className="h-3 w-3" />
                          <span>{ev.max_capacity}</span>
                        </Badge>
                      )}
                      {ev.visibility === "restricted" && (
                        <Badge variant="amber" size="sm">
                          Restricted
                        </Badge>
                      )}
                    </div>

                    <div className="space-y-1 text-xs text-[var(--ink-secondary)]">
                      <p className="inline-flex items-center gap-1.5 min-w-0 truncate tabular-nums">
                        <Calendar className="h-3.5 w-3.5 shrink-0 text-[var(--ink-tertiary)]" />
                        <span className="truncate">
                          {formatDateTimeRange(ev.start_time, ev.end_time)}
                        </span>
                      </p>
                      {ev.venue && (
                        <p className="inline-flex items-center gap-1.5 min-w-0 truncate">
                          <MapPin className="h-3.5 w-3.5 shrink-0 text-[var(--ink-tertiary)]" />
                          <span className="truncate">{ev.venue}</span>
                        </p>
                      )}
                    </div>
                  </div>

                  <div className="pt-3 border-t border-[var(--card-line)] flex items-center justify-between text-xs text-[var(--ink-tertiary)]">
                    <span className="font-mono text-[11px] truncate">
                      {ev.slug}
                    </span>
                    <span className="inline-flex items-center gap-1 shrink-0 font-medium group-hover:text-[var(--ink-primary)] transition-colors">
                      <span>Details</span>
                      <ArrowRight className="h-3.5 w-3.5 transition-transform duration-150 group-hover:translate-x-0.5" />
                    </span>
                  </div>
                </div>
              </Link>
            );
          })}
        </div>
      )}

      {/* Quick Create Event Modal */}
      <CreateEventModal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        onCreate={handleCreate}
        isPending={createEvent.isPending}
        festStartDate={fest.start_date}
        festEndDate={fest.end_date}
      />
    </div>
  );
}
