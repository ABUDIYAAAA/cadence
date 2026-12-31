"use client";

import React, { useMemo, useState } from "react";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import {
  AlertTriangle,
  Calendar as CalendarIcon,
  CalendarRange,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Clock,
  Layers,
  MapPin,
  RefreshCw,
} from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { eventsService } from "@/services/events.service";
import { apiErrorMessage, cn } from "@/lib/utils";
import type {
  FestTimelineEntry,
  TimelineConflict,
  TimelineEntryKind,
} from "@/types/events";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { AdminTablePageSkeleton } from "@/components/ui/skeleton";

type ViewMode = "timetable" | "calendar" | "conflicts";

const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

function dateKey(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function formatTime(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

function formatTimeRange(start?: string | null, end?: string | null): string {
  if (!start) return "Unscheduled";
  const s = formatTime(start);
  if (!end) return s;
  return `${s} – ${formatTime(end)}`;
}

function formatDayHeading(isoKey: string): string {
  const [y, m, d] = isoKey.split("-").map(Number);
  const dt = new Date(y, (m || 1) - 1, d || 1);
  return dt.toLocaleDateString([], {
    weekday: "long",
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function kindMeta(kind: TimelineEntryKind) {
  switch (kind) {
    case "event":
      return {
        label: "Event",
        chip: "bg-blue-500/12 text-blue-600 dark:text-blue-400 border-blue-500/25",
        dot: "bg-blue-500",
      };
    case "timeline_item":
      return {
        label: "Operation",
        chip: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-400 border-emerald-500/25",
        dot: "bg-emerald-500",
      };
    case "task":
      return {
        label: "Task",
        chip: "bg-amber-500/12 text-amber-700 dark:text-amber-400 border-amber-500/25",
        dot: "bg-amber-500",
      };
  }
}

export default function TimelinePageClient() {
  const { slug, fest, isLoading: workspaceLoading } = useFestWorkspace();

  const [view, setView] = useState<ViewMode>("timetable");
  const [showEvents, setShowEvents] = useState(true);
  const [showItems, setShowItems] = useState(true);
  const [showTasks, setShowTasks] = useState(true);
  const [venueFilter, setVenueFilter] = useState("");
  const [conflictsOnly, setConflictsOnly] = useState(false);

  const [monthCursor, setMonthCursor] = useState(() => {
    const now = new Date();
    return new Date(now.getFullYear(), now.getMonth(), 1);
  });
  const [selectedDayKey, setSelectedDayKey] = useState<string | null>(null);

  const typesParam = useMemo(() => {
    const active: string[] = [];
    if (showEvents) active.push("event");
    if (showItems) active.push("timeline_item");
    if (showTasks) active.push("task");
    return active.length > 0 ? active.join(",") : "event";
  }, [showEvents, showItems, showTasks]);

  const {
    data,
    isLoading,
    isFetching,
    isError,
    error,
    refetch,
  } = useQuery({
    queryKey: ["fest-timeline", slug, typesParam],
    queryFn: () =>
      eventsService.getFestTimeline(slug, {
        types: typesParam,
        include_unscheduled: true,
      }),
    enabled: Boolean(fest),
  });

  const allItems = useMemo(() => data?.items ?? [], [data?.items]);
  const conflicts = useMemo(() => data?.conflicts ?? [], [data?.conflicts]);
  const summary = data?.summary;

  const filteredItems = useMemo(() => {
    const vNorm = venueFilter.trim().toLowerCase();
    return allItems.filter((item) => {
      if (vNorm && (item.venue ?? "").trim().toLowerCase() !== vNorm) {
        return false;
      }
      if (conflictsOnly && !item.has_venue_conflict && !item.has_time_overlap) {
        return false;
      }
      return true;
    });
  }, [allItems, venueFilter, conflictsOnly]);

  const filteredConflicts = useMemo(() => {
    const vNorm = venueFilter.trim().toLowerCase();
    if (!vNorm) return conflicts;
    return conflicts.filter(
      (c) => (c.venue ?? "").trim().toLowerCase() === vNorm
    );
  }, [conflicts, venueFilter]);

  const venueOptions = useMemo(() => {
    const list = summary?.venues ?? [];
    return [
      { value: "", label: "All venues" },
      ...list.map((v) => ({ value: v, label: v })),
    ];
  }, [summary?.venues]);

  const entriesByDay = useMemo(() => {
    const map = new Map<string, FestTimelineEntry[]>();
    for (const entry of filteredItems) {
      if (!entry.start_time) continue;
      const start = new Date(entry.start_time);
      if (Number.isNaN(start.getTime())) continue;
      const key = dateKey(start);
      const bucket = map.get(key) ?? [];
      bucket.push(entry);
      map.set(key, bucket);
    }
    return map;
  }, [filteredItems]);

  const sortedDayKeys = useMemo(
    () => Array.from(entriesByDay.keys()).sort(),
    [entriesByDay]
  );

  const calendarCells = useMemo(() => {
    const year = monthCursor.getFullYear();
    const month = monthCursor.getMonth();
    const first = new Date(year, month, 1);
    const offset = first.getDay();
    const daysInMonth = new Date(year, month + 1, 0).getDate();
    const cells: Array<{ date: Date; inMonth: boolean }> = [];
    for (let i = offset - 1; i >= 0; i--) {
      cells.push({ date: new Date(year, month, -i), inMonth: false });
    }
    for (let d = 1; d <= daysInMonth; d++) {
      cells.push({ date: new Date(year, month, d), inMonth: true });
    }
    while (cells.length % 7 !== 0) {
      cells.push({
        date: new Date(year, month + 1, cells.length - offset - daysInMonth + 1),
        inMonth: false,
      });
    }
    return cells;
  }, [monthCursor]);

  if (workspaceLoading || !fest) {
    return <AdminTablePageSkeleton />;
  }

  const venueConflictCount = summary?.venue_conflict_count ?? 0;
  const timeOverlapCount = summary?.time_overlap_count ?? 0;
  const todayKey = dateKey(new Date());

  const activeDayEntries = selectedDayKey
    ? entriesByDay.get(selectedDayKey) ?? []
    : [];

  return (
    <div className="mx-auto w-full max-w-6xl space-y-6 font-sans">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex items-center gap-2">
            <CalendarRange className="h-5 w-5 text-[var(--ink-secondary)]" />
            <h1 className="text-xl font-bold tracking-tight text-[var(--ink-primary)]">
              Fest Timeline
            </h1>
          </div>
          <p className="text-xs text-[var(--ink-secondary)]">
            Unified timetable of events, event operations, and tasks with automatic venue &amp; time conflict detection.
          </p>
        </div>

        <Button
          type="button"
          variant="outline"
          size="sm"
          className="gap-1.5 text-xs"
          onClick={() => void refetch()}
          disabled={isFetching}
        >
          <RefreshCw className={cn("h-3.5 w-3.5", isFetching && "animate-spin")} />
          <span>Refresh</span>
        </Button>
      </div>

      {/* Summary & Conflict KPI Strip */}
      <div className="grid grid-cols-2 sm:grid-cols-5 gap-3">
        <div className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] px-3.5 py-2.5">
          <p className="text-[11px] text-[var(--ink-tertiary)]">Events</p>
          <p className="text-lg font-bold text-[var(--ink-primary)]">
            {summary?.total_events ?? 0}
          </p>
        </div>
        <div className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] px-3.5 py-2.5">
          <p className="text-[11px] text-[var(--ink-tertiary)]">Operations</p>
          <p className="text-lg font-bold text-[var(--ink-primary)]">
            {summary?.total_timeline_items ?? 0}
          </p>
        </div>
        <div className="rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid)] px-3.5 py-2.5">
          <p className="text-[11px] text-[var(--ink-tertiary)]">Tasks</p>
          <p className="text-lg font-bold text-[var(--ink-primary)]">
            {summary?.total_tasks ?? 0}
          </p>
        </div>
        <button
          type="button"
          onClick={() => setView("conflicts")}
          className={cn(
            "text-left rounded-[12px] border px-3.5 py-2.5 transition-colors cursor-pointer",
            venueConflictCount > 0
              ? "border-[var(--color-coral)]/40 bg-[var(--color-coral-dim)]"
              : "border-[var(--card-line)] bg-[var(--card-solid)] hover:bg-[var(--card-solid-subtle)]"
          )}
        >
          <p className="text-[11px] text-[var(--ink-secondary)] flex items-center gap-1">
            <MapPin className="h-3 w-3" />
            Venue conflicts
          </p>
          <p
            className={cn(
              "text-lg font-bold",
              venueConflictCount > 0
                ? "text-[var(--color-coral)]"
                : "text-[var(--ink-primary)]"
            )}
          >
            {venueConflictCount}
          </p>
        </button>
        <button
          type="button"
          onClick={() => setView("conflicts")}
          className={cn(
            "text-left rounded-[12px] border px-3.5 py-2.5 transition-colors cursor-pointer",
            timeOverlapCount > 0
              ? "border-amber-500/40 bg-amber-500/10"
              : "border-[var(--card-line)] bg-[var(--card-solid)] hover:bg-[var(--card-solid-subtle)]"
          )}
        >
          <p className="text-[11px] text-[var(--ink-secondary)] flex items-center gap-1">
            <Clock className="h-3 w-3" />
            Time overlaps
          </p>
          <p
            className={cn(
              "text-lg font-bold",
              timeOverlapCount > 0
                ? "text-amber-600 dark:text-amber-400"
                : "text-[var(--ink-primary)]"
            )}
          >
            {timeOverlapCount}
          </p>
        </button>
      </div>

      {/* View Switcher & Filters */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-[14px] border border-[var(--card-line)] bg-[var(--card-solid)] px-3.5 py-2.5">
        <div className="flex items-center gap-1 rounded-[10px] bg-[var(--card-solid-subtle)] p-1">
          <button
            type="button"
            onClick={() => setView("timetable")}
            className={cn(
              "flex items-center gap-1.5 rounded-[8px] px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer",
              view === "timetable"
                ? "bg-[var(--card-solid)] text-[var(--ink-primary)] shadow-xs"
                : "text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
            )}
          >
            <Layers className="h-3.5 w-3.5" />
            <span>Timetable</span>
          </button>
          <button
            type="button"
            onClick={() => setView("calendar")}
            className={cn(
              "flex items-center gap-1.5 rounded-[8px] px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer",
              view === "calendar"
                ? "bg-[var(--card-solid)] text-[var(--ink-primary)] shadow-xs"
                : "text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
            )}
          >
            <CalendarIcon className="h-3.5 w-3.5" />
            <span>Calendar</span>
          </button>
          <button
            type="button"
            onClick={() => setView("conflicts")}
            className={cn(
              "flex items-center gap-1.5 rounded-[8px] px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer",
              view === "conflicts"
                ? "bg-[var(--card-solid)] text-[var(--ink-primary)] shadow-xs"
                : "text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
            )}
          >
            <AlertTriangle className="h-3.5 w-3.5" />
            <span>Conflicts</span>
            {(venueConflictCount > 0 || timeOverlapCount > 0) && (
              <span className="ml-0.5 rounded-full bg-[var(--color-coral)] px-1.5 py-0.5 text-[10px] font-bold text-white leading-none">
                {venueConflictCount + timeOverlapCount}
              </span>
            )}
          </button>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {view !== "conflicts" && (
            <>
              <label className="flex items-center gap-1.5 text-xs text-[var(--ink-secondary)] cursor-pointer select-none px-2 py-1 rounded-[8px] border border-[var(--card-line)]">
                <input
                  type="checkbox"
                  checked={showEvents}
                  onChange={(e) => setShowEvents(e.target.checked)}
                  className="accent-blue-500"
                />
                <span>Events</span>
              </label>
              <label className="flex items-center gap-1.5 text-xs text-[var(--ink-secondary)] cursor-pointer select-none px-2 py-1 rounded-[8px] border border-[var(--card-line)]">
                <input
                  type="checkbox"
                  checked={showItems}
                  onChange={(e) => setShowItems(e.target.checked)}
                  className="accent-emerald-500"
                />
                <span>Operations</span>
              </label>
              <label className="flex items-center gap-1.5 text-xs text-[var(--ink-secondary)] cursor-pointer select-none px-2 py-1 rounded-[8px] border border-[var(--card-line)]">
                <input
                  type="checkbox"
                  checked={showTasks}
                  onChange={(e) => setShowTasks(e.target.checked)}
                  className="accent-amber-500"
                />
                <span>Tasks</span>
              </label>
              <label className="flex items-center gap-1.5 text-xs text-[var(--ink-secondary)] cursor-pointer select-none px-2 py-1 rounded-[8px] border border-[var(--card-line)]">
                <input
                  type="checkbox"
                  checked={conflictsOnly}
                  onChange={(e) => setConflictsOnly(e.target.checked)}
                  className="accent-red-500"
                />
                <span>Conflicts only</span>
              </label>
            </>
          )}
          <div className="w-40">
            <Select
              value={venueFilter}
              onChange={(val) => setVenueFilter(val)}
              options={venueOptions}
              placeholder="All venues"
            />
          </div>
        </div>
      </div>

      {isError && (
        <Alert variant="error">
          {apiErrorMessage(error, "Failed to load fest timeline.")}
        </Alert>
      )}

      {isLoading ? (
        <AdminTablePageSkeleton />
      ) : view === "timetable" ? (
        sortedDayKeys.length === 0 ? (
          <div className="rounded-[16px] border border-dashed border-[var(--card-line)] bg-[var(--card-solid)] py-14 text-center">
            <p className="text-sm font-medium text-[var(--ink-primary)]">
              No scheduled items match your filters
            </p>
            <p className="mt-1 text-xs text-[var(--ink-secondary)]">
              Events, event operations, and scheduled tasks will appear here chronologically.
            </p>
          </div>
        ) : (
          <div className="space-y-5">
            {sortedDayKeys.map((day) => {
              const items = entriesByDay.get(day) ?? [];
              return (
                <section
                  key={day}
                  className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] overflow-hidden"
                >
                  <header className="flex items-center justify-between border-b border-[var(--card-line)] bg-[var(--card-solid-subtle)] px-4 py-2.5">
                    <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--ink-primary)]">
                      {formatDayHeading(day)}
                    </h2>
                    <span className="text-[11px] text-[var(--ink-tertiary)]">
                      {items.length} item{items.length === 1 ? "" : "s"}
                    </span>
                  </header>
                  <div className="divide-y divide-[var(--card-line)]">
                    {items.map((item) => {
                      const meta = kindMeta(item.kind);
                      const eventHref = item.event_slug
                        ? `/fests/${encodeURIComponent(slug)}/events/${encodeURIComponent(item.event_slug)}`
                        : null;
                      return (
                        <div
                          key={`${item.kind}-${item.id}`}
                          className="flex flex-wrap sm:flex-nowrap items-start gap-3 px-4 py-3 hover:bg-[var(--card-solid-subtle)]/50 transition-colors"
                        >
                          <div className="w-36 shrink-0 text-xs font-mono text-[var(--ink-secondary)] pt-0.5">
                            {formatTimeRange(item.start_time, item.end_time)}
                          </div>
                          <div className="min-w-0 flex-1 space-y-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span
                                className={cn(
                                  "inline-flex items-center rounded-full border px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wider",
                                  meta.chip
                                )}
                              >
                                {meta.label}
                              </span>
                              {eventHref ? (
                                <Link
                                  href={eventHref}
                                  className="text-sm font-semibold text-[var(--ink-primary)] hover:underline truncate"
                                >
                                  {item.title}
                                </Link>
                              ) : (
                                <span className="text-sm font-semibold text-[var(--ink-primary)] truncate">
                                  {item.title}
                                </span>
                              )}
                              {item.has_venue_conflict && (
                                <Badge variant="coral" className="text-[10px] gap-1">
                                  <AlertTriangle className="h-3 w-3" />
                                  Venue conflict
                                </Badge>
                              )}
                              {item.has_time_overlap && (
                                <Badge variant="amber" className="text-[10px] gap-1">
                                  <Clock className="h-3 w-3" />
                                  Time overlap
                                </Badge>
                              )}
                            </div>
                            <div className="flex flex-wrap items-center gap-3 text-[11px] text-[var(--ink-secondary)]">
                              {item.venue && (
                                <span className="inline-flex items-center gap-1">
                                  <MapPin className="h-3 w-3" />
                                  {item.venue}
                                </span>
                              )}
                              {item.event_name && item.kind !== "event" && (
                                <span className="truncate">
                                  Event: {item.event_name}
                                </span>
                              )}
                              {item.status && (
                                <span className="capitalize">
                                  Status: {item.status.replaceAll("_", " ")}
                                </span>
                              )}
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </section>
              );
            })}
          </div>
        )
      ) : view === "calendar" ? (
        <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
          <div className="lg:col-span-2 rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] overflow-hidden">
            <div className="flex items-center justify-between border-b border-[var(--card-line)] px-4 py-3">
              <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
                {monthCursor.toLocaleDateString([], {
                  month: "long",
                  year: "numeric",
                })}
              </h2>
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-7 px-2.5 text-xs"
                  onClick={() => {
                    const now = new Date();
                    setMonthCursor(new Date(now.getFullYear(), now.getMonth(), 1));
                    setSelectedDayKey(dateKey(now));
                  }}
                >
                  Today
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  aria-label="Previous month"
                  onClick={() =>
                    setMonthCursor(
                      (prev) => new Date(prev.getFullYear(), prev.getMonth() - 1, 1)
                    )
                  }
                >
                  <ChevronLeft className="h-4 w-4" />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="h-7 w-7"
                  aria-label="Next month"
                  onClick={() =>
                    setMonthCursor(
                      (prev) => new Date(prev.getFullYear(), prev.getMonth() + 1, 1)
                    )
                  }
                >
                  <ChevronRight className="h-4 w-4" />
                </Button>
              </div>
            </div>

            <div className="grid grid-cols-7 border-b border-[var(--card-line)] bg-[var(--card-solid-subtle)]">
              {WEEKDAYS.map((wd) => (
                <div
                  key={wd}
                  className="px-2 py-2 text-center text-[11px] font-semibold uppercase tracking-wider text-[var(--ink-tertiary)]"
                >
                  {wd}
                </div>
              ))}
            </div>

            <div className="grid grid-cols-7">
              {calendarCells.map(({ date, inMonth }) => {
                const key = dateKey(date);
                const dayItems = entriesByDay.get(key) ?? [];
                const isSelected = selectedDayKey === key;
                const isToday = key === todayKey;
                const hasConflict = dayItems.some(
                  (i) => i.has_venue_conflict || i.has_time_overlap
                );
                return (
                  <button
                    key={key}
                    type="button"
                    onClick={() => setSelectedDayKey(key)}
                    className={cn(
                      "min-h-[92px] p-1.5 border-b border-r border-[var(--card-line)] text-left align-top transition-colors cursor-pointer",
                      !inMonth && "bg-[var(--card-solid-subtle)]/40 opacity-60",
                      isSelected
                        ? "bg-blue-500/8 ring-1 ring-inset ring-blue-500/40"
                        : "hover:bg-[var(--card-solid-subtle)]/60"
                    )}
                  >
                    <div className="flex items-center justify-between mb-1">
                      <span
                        className={cn(
                          "inline-flex h-5 min-w-5 items-center justify-center rounded-full px-1 text-[11px] font-semibold",
                          isToday
                            ? "bg-[var(--color-dark)] text-[var(--ink-inverse)]"
                            : "text-[var(--ink-primary)]"
                        )}
                      >
                        {date.getDate()}
                      </span>
                      {hasConflict && (
                        <AlertTriangle className="h-3 w-3 text-[var(--color-coral)]" />
                      )}
                    </div>
                    <div className="space-y-0.5">
                      {dayItems.slice(0, 3).map((item) => {
                        const meta = kindMeta(item.kind);
                        return (
                          <div
                            key={`${item.kind}-${item.id}`}
                            className="flex items-center gap-1 rounded px-1 py-0.5 text-[10px] truncate bg-[var(--card-solid-subtle)] text-[var(--ink-primary)]"
                          >
                            <span
                              className={cn("h-1.5 w-1.5 shrink-0 rounded-full", meta.dot)}
                            />
                            <span className="truncate">{item.title}</span>
                          </div>
                        );
                      })}
                      {dayItems.length > 3 && (
                        <p className="text-[10px] text-[var(--ink-tertiary)] px-1">
                          +{dayItems.length - 3} more
                        </p>
                      )}
                    </div>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Day Details Panel */}
          <aside className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-4 space-y-3 h-fit">
            <h3 className="text-xs font-semibold uppercase tracking-wider text-[var(--ink-secondary)]">
              {selectedDayKey ? formatDayHeading(selectedDayKey) : "Select a day"}
            </h3>
            {!selectedDayKey ? (
              <p className="text-xs text-[var(--ink-tertiary)]">
                Click any date on the calendar to inspect its events, operations, and tasks.
              </p>
            ) : activeDayEntries.length === 0 ? (
              <p className="text-xs text-[var(--ink-tertiary)]">
                No scheduled items on this day.
              </p>
            ) : (
              <div className="space-y-2">
                {activeDayEntries.map((item) => {
                  const meta = kindMeta(item.kind);
                  return (
                    <div
                      key={`${item.kind}-${item.id}`}
                      className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 p-2.5 space-y-1"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span
                          className={cn(
                            "rounded-full border px-1.5 py-0.5 text-[9px] font-semibold uppercase tracking-wider",
                            meta.chip
                          )}
                        >
                          {meta.label}
                        </span>
                        <span className="text-[10px] font-mono text-[var(--ink-tertiary)]">
                          {formatTimeRange(item.start_time, item.end_time)}
                        </span>
                      </div>
                      <p className="text-xs font-semibold text-[var(--ink-primary)]">
                        {item.title}
                      </p>
                      {item.venue && (
                        <p className="text-[11px] text-[var(--ink-secondary)] flex items-center gap-1">
                          <MapPin className="h-3 w-3" />
                          {item.venue}
                        </p>
                      )}
                      {item.has_venue_conflict && (
                        <p className="text-[10px] font-medium text-[var(--color-coral)] flex items-center gap-1">
                          <AlertTriangle className="h-3 w-3" />
                          Venue conflict detected
                        </p>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </aside>
        </div>
      ) : (
        /* Conflicts Panel */
        <div className="space-y-3">
          {filteredConflicts.length === 0 ? (
            <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] py-14 text-center space-y-2">
              <CheckCircle2 className="h-8 w-8 mx-auto text-emerald-500" />
              <p className="text-sm font-semibold text-[var(--ink-primary)]">
                No conflicts detected
              </p>
              <p className="text-xs text-[var(--ink-secondary)]">
                All visible events and venue schedules are conflict-free.
              </p>
            </div>
          ) : (
            filteredConflicts.map((conflict: TimelineConflict) => {
              const isVenue = conflict.type === "venue";
              return (
                <div
                  key={conflict.id}
                  className={cn(
                    "rounded-[14px] border p-4 space-y-3",
                    isVenue
                      ? "border-[var(--color-coral)]/35 bg-[var(--color-coral-dim)]/40"
                      : "border-amber-500/35 bg-amber-500/5"
                  )}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      {isVenue ? (
                        <MapPin className="h-4 w-4 text-[var(--color-coral)]" />
                      ) : (
                        <Clock className="h-4 w-4 text-amber-600 dark:text-amber-400" />
                      )}
                      <span className="text-xs font-semibold text-[var(--ink-primary)]">
                        {isVenue
                          ? `Venue conflict at "${conflict.venue}"`
                          : "Overlapping events"}
                      </span>
                    </div>
                    <span className="text-[11px] font-mono text-[var(--ink-secondary)]">
                      Overlap: {formatTime(conflict.overlap_start)} –{" "}
                      {formatTime(conflict.overlap_end)}
                    </span>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    {conflict.entries.map((ref) => {
                      const href = ref.event_slug
                        ? `/fests/${encodeURIComponent(slug)}/events/${encodeURIComponent(ref.event_slug)}`
                        : null;
                      return (
                        <div
                          key={`${ref.kind}-${ref.id}`}
                          className="rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid)] p-3 space-y-1"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-[10px] uppercase font-semibold tracking-wider text-[var(--ink-tertiary)]">
                              {ref.kind === "event" ? "Event" : "Operation"}
                            </span>
                            <span className="text-[10px] font-mono text-[var(--ink-secondary)]">
                              {formatTimeRange(ref.start_time, ref.end_time)}
                            </span>
                          </div>
                          {href ? (
                            <Link
                              href={href}
                              className="block text-xs font-semibold text-[var(--ink-primary)] hover:underline"
                            >
                              {ref.title}
                            </Link>
                          ) : (
                            <p className="text-xs font-semibold text-[var(--ink-primary)]">
                              {ref.title}
                            </p>
                          )}
                          {ref.venue && (
                            <p className="text-[11px] text-[var(--ink-secondary)]">
                              Venue: {ref.venue}
                            </p>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              );
            })
          )}
        </div>
      )}
    </div>
  );
}
