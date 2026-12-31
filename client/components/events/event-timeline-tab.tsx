"use client";

import React, { useMemo, useState } from "react";
import { Clock, Edit2, MapPin, Plus, Trash2 } from "lucide-react";
import {
  useCreateTimelineItem,
  useDeleteTimelineItem,
  useEventTimeline,
  useUpdateTimelineItem,
  useUpdateTimelineVisibility,
} from "@/hooks/events/use-event-management";
import { useToast } from "@/providers/toast-provider";
import { apiErrorMessage } from "@/lib/utils";
import type { TimelineItemResponse } from "@/types/events";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";

function toLocalDateTime(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function formatRange(startIso: string, endIso: string | null): string {
  const start = new Date(startIso);
  if (Number.isNaN(start.getTime())) return "—";
  const dateFmt = (d: Date) =>
    d.toLocaleDateString([], { month: "short", day: "numeric" });
  const timeFmt = (d: Date) =>
    d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

  if (!endIso) return `${dateFmt(start)}, ${timeFmt(start)}`;
  const end = new Date(endIso);
  if (Number.isNaN(end.getTime())) return `${dateFmt(start)}, ${timeFmt(start)}`;
  const sameDay =
    start.getFullYear() === end.getFullYear() &&
    start.getMonth() === end.getMonth() &&
    start.getDate() === end.getDate();
  if (sameDay) {
    return `${dateFmt(start)}, ${timeFmt(start)} – ${timeFmt(end)}`;
  }
  return `${dateFmt(start)}, ${timeFmt(start)} – ${dateFmt(end)}, ${timeFmt(end)}`;
}

export function EventTimelineTab({
  festSlug,
  eventSlug,
  eventStartTime,
  canManage,
}: {
  festSlug: string;
  eventSlug: string;
  eventStartTime: string;
  canManage: boolean;
}) {
  const toast = useToast();
  const { data, isLoading, isError, error, refetch } = useEventTimeline(
    festSlug,
    eventSlug
  );

  const createItem = useCreateTimelineItem(festSlug, eventSlug);
  const updateItem = useUpdateTimelineItem(festSlug, eventSlug);
  const deleteItem = useDeleteTimelineItem(festSlug, eventSlug);
  const updateVisibility = useUpdateTimelineVisibility(festSlug, eventSlug);

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<TimelineItemResponse | null>(null);
  const [title, setTitle] = useState("");
  const [venue, setVenue] = useState("");
  const [description, setDescription] = useState("");
  const [startTime, setStartTime] = useState("");
  const [endTime, setEndTime] = useState("");
  const [formError, setFormError] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const items = useMemo(() => {
    const list = data?.items ?? [];
    return [...list].sort(
      (a, b) =>
        new Date(a.start_time).getTime() - new Date(b.start_time).getTime()
    );
  }, [data?.items]);

  const timelinePublic = Boolean(data?.timeline_public);

  const openCreate = () => {
    setEditing(null);
    setTitle("");
    setVenue("");
    setDescription("");
    setStartTime(toLocalDateTime(eventStartTime));
    setEndTime("");
    setFormError(null);
    setDialogOpen(true);
  };

  const openEdit = (item: TimelineItemResponse) => {
    setEditing(item);
    setTitle(item.title);
    setVenue(item.venue ?? "");
    setDescription(item.description ?? "");
    setStartTime(toLocalDateTime(item.start_time));
    setEndTime(toLocalDateTime(item.end_time));
    setFormError(null);
    setDialogOpen(true);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setFormError(null);

    const trimmedTitle = title.trim();
    if (trimmedTitle.length < 2) {
      setFormError("Title must be at least 2 characters.");
      return;
    }
    if (!startTime) {
      setFormError("Start time is required.");
      return;
    }
    const startISO = new Date(startTime).toISOString();
    const endISO = endTime ? new Date(endTime).toISOString() : null;
    if (endISO && new Date(endISO) < new Date(startISO)) {
      setFormError("End time must be on or after start time.");
      return;
    }

    try {
      if (editing) {
        await updateItem.mutateAsync({
          itemId: editing.id,
          payload: {
            title: trimmedTitle,
            venue: venue.trim(),
            description: description.trim(),
            start_time: startISO,
            end_time: endISO,
          },
        });
        toast.success(`Updated "${trimmedTitle}".`, "Timeline updated");
      } else {
        await createItem.mutateAsync({
          title: trimmedTitle,
          venue: venue.trim(),
          description: description.trim(),
          start_time: startISO,
          end_time: endISO,
        });
        toast.success(`Added "${trimmedTitle}".`, "Timeline item added");
      }
      setDialogOpen(false);
    } catch (err) {
      setFormError(apiErrorMessage(err, "Failed to save timeline item."));
    }
  };

  const handleDelete = async (item: TimelineItemResponse) => {
    setDeletingId(item.id);
    try {
      await deleteItem.mutateAsync(item.id);
      toast.info(`Removed "${item.title}" from timeline.`);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to delete item."), "Error");
    } finally {
      setDeletingId(null);
    }
  };

  const handleToggleVisibility = async (next: boolean) => {
    try {
      await updateVisibility.mutateAsync(next);
      toast.success(
        next ? "Timeline is now public." : "Timeline is now hidden."
      );
    } catch (err) {
      toast.error(
        apiErrorMessage(err, "Failed to update visibility."),
        "Error"
      );
    }
  };

  const isSaving = createItem.isPending || updateItem.isPending;

  return (
    <div className="space-y-5 font-sans">
      {/* Header Controls */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-4 sm:p-5">
        <label
          className={`flex items-start gap-3 ${canManage ? "cursor-pointer" : "opacity-80"}`}
        >
          <input
            type="checkbox"
            checked={timelinePublic}
            onChange={(e) => void handleToggleVisibility(e.target.checked)}
            disabled={!canManage || updateVisibility.isPending}
            className="mt-0.5 h-4 w-4 rounded accent-[var(--color-blue)] cursor-pointer disabled:cursor-not-allowed"
          />
          <div>
            <p className="text-xs font-semibold text-[var(--ink-primary)]">
              Public timeline
            </p>
            <p className="text-[11px] text-[var(--ink-secondary)] mt-0.5">
              Make this event&apos;s schedule visible to participants.
            </p>
          </div>
        </label>

        {canManage && (
          <Button
            type="button"
            variant="primary"
            size="sm"
            onClick={openCreate}
            className="h-9 px-4 text-xs gap-1.5 shrink-0"
          >
            <Plus className="h-3.5 w-3.5" />
            <span>Add milestone</span>
          </Button>
        )}
      </div>

      {isError && (
        <Alert variant="error" title="Could not load timeline">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>{apiErrorMessage(error, "Failed to load timeline.")}</span>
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

      {/* Timeline List */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5">
        {isLoading ? (
          <div className="space-y-3">
            {Array.from({ length: 3 }).map((_, i) => (
              <Skeleton key={i} className="h-16 w-full rounded-[12px]" />
            ))}
          </div>
        ) : items.length === 0 ? (
          <EmptyState
            title="No timeline milestones yet"
            description="Add sessions, check-ins, rounds, or ceremonies to map out this event's schedule."
            action={
              canManage ? (
                <Button
                  type="button"
                  variant="primary"
                  size="sm"
                  onClick={openCreate}
                  className="gap-1.5"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>Add first milestone</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="relative space-y-3 pl-5 before:absolute before:left-[7px] before:top-2 before:bottom-2 before:w-px before:bg-[var(--card-line)]">
            {items.map((item) => (
              <div
                key={item.id}
                className="relative flex flex-col sm:flex-row sm:items-start justify-between gap-3 rounded-[12px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/40 p-4"
              >
                <span className="absolute -left-[21px] top-5 h-2.5 w-2.5 rounded-full border-2 border-[var(--card-solid)] bg-[var(--color-blue)]" />

                <div className="space-y-1 min-w-0 flex-1">
                  <p className="text-sm font-semibold text-[var(--ink-primary)]">
                    {item.title}
                  </p>
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-[var(--ink-secondary)]">
                    <span className="inline-flex items-center gap-1.5 tabular-nums">
                      <Clock className="h-3.5 w-3.5 text-[var(--ink-tertiary)]" />
                      <span>{formatRange(item.start_time, item.end_time)}</span>
                    </span>
                    {item.venue && (
                      <span className="inline-flex items-center gap-1.5">
                        <MapPin className="h-3.5 w-3.5 text-[var(--ink-tertiary)]" />
                        <span>{item.venue}</span>
                      </span>
                    )}
                  </div>
                  {item.description && (
                    <p className="text-xs text-[var(--ink-secondary)] pt-1">
                      {item.description}
                    </p>
                  )}
                </div>

                {canManage && (
                  <div className="flex items-center gap-1 shrink-0">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={`Edit ${item.title}`}
                      onClick={() => openEdit(item)}
                      className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)]"
                    >
                      <Edit2 className="h-3.5 w-3.5" />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={`Delete ${item.title}`}
                      disabled={deletingId === item.id}
                      isLoading={deletingId === item.id}
                      onClick={() => void handleDelete(item)}
                      className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)]"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      {/* Add / Edit Milestone Dialog */}
      <Dialog
        open={dialogOpen}
        onClose={() => {
          if (!isSaving) setDialogOpen(false);
        }}
        title={editing ? "Edit Timeline Milestone" : "Add Timeline Milestone"}
        description="Items must fall within the event's start and end dates."
        footer={
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setDialogOpen(false)}
              disabled={isSaving}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              size="sm"
              form="timeline-item-form"
              isLoading={isSaving}
            >
              {editing ? "Save changes" : "Add milestone"}
            </Button>
          </div>
        }
      >
        <form
          id="timeline-item-form"
          onSubmit={handleSubmit}
          className="space-y-3.5 font-sans text-xs"
        >
          {formError && (
            <Alert variant="error" title="Could not save milestone">
              {formError}
            </Alert>
          )}
          <Input
            label="Title *"
            placeholder="e.g. Opening Ceremony"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            disabled={isSaving}
            required
          />
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Input
              label="Start time *"
              type="datetime-local"
              value={startTime}
              onChange={(e) => setStartTime(e.target.value)}
              disabled={isSaving}
              required
            />
            <Input
              label="End time (optional)"
              type="datetime-local"
              value={endTime}
              onChange={(e) => setEndTime(e.target.value)}
              disabled={isSaving}
            />
          </div>
          <Input
            label="Venue (optional)"
            placeholder="e.g. Hall A"
            value={venue}
            onChange={(e) => setVenue(e.target.value)}
            disabled={isSaving}
          />
          <Textarea
            label="Description (optional)"
            rows={3}
            placeholder="Short note about this session..."
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            disabled={isSaving}
          />
        </form>
      </Dialog>
    </div>
  );
}
