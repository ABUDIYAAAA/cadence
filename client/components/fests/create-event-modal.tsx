"use client";

import React, { useState } from "react";
import { ArrowRight } from "lucide-react";
import type {
  CreateEventRequest,
  EventResponse,
  EventStatus,
} from "@/types/events";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";

const STATUS_OPTIONS = [
  { value: "draft", label: "Draft" },
  { value: "published", label: "Published" },
  { value: "archived", label: "Archived" },
];

function formatBound(iso: string): string {
  return new Date(iso).toLocaleDateString([], {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function toLocalDateTimeValue(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function CreateEventModal({
  open,
  onClose,
  onCreate,
  isPending,
  festStartDate,
  festEndDate,
}: {
  open: boolean;
  onClose: () => void;
  onCreate: (payload: CreateEventRequest) => Promise<EventResponse>;
  isPending: boolean;
  festStartDate?: string | null;
  festEndDate?: string | null;
}) {
  const [name, setName] = useState("");
  const [status, setStatus] = useState<EventStatus>("draft");
  const [startTime, setStartTime] = useState(() =>
    toLocalDateTimeValue(festStartDate)
  );
  const [endTime, setEndTime] = useState(() =>
    toLocalDateTimeValue(festEndDate)
  );
  const [error, setError] = useState<string | null>(null);

  const reset = () => {
    setName("");
    setStatus("draft");
    setStartTime(toLocalDateTimeValue(festStartDate));
    setEndTime(toLocalDateTimeValue(festEndDate));
    setError(null);
  };

  const handleClose = () => {
    if (isPending) return;
    reset();
    onClose();
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    const trimmedName = name.trim();
    if (trimmedName.length < 2 || trimmedName.length > 200) {
      setError("Event name must be between 2 and 200 characters.");
      return;
    }

    if (!startTime || !endTime) {
      setError("Both start and end date & time are required.");
      return;
    }

    const startDate = new Date(startTime);
    const endDate = new Date(endTime);
    if (Number.isNaN(startDate.getTime()) || Number.isNaN(endDate.getTime())) {
      setError("Please enter valid start and end dates.");
      return;
    }
    if (endDate < startDate) {
      setError("End date & time must be on or after the start date & time.");
      return;
    }

    try {
      await onCreate({
        name: trimmedName,
        status,
        start_time: startDate.toISOString(),
        end_time: endDate.toISOString(),
      });
      reset();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to create event."));
    }
  };

  const hasFestBounds = Boolean(festStartDate || festEndDate);

  return (
    <Dialog
      open={open}
      onClose={handleClose}
      title="Create Event"
      description="Start with the basics. You can add description, venue, capacity, prizes, and team rules on the next page."
      footer={
        <div className="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={handleClose}
            disabled={isPending}
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant="primary"
            size="sm"
            form="quick-create-event-form"
            isLoading={isPending}
            className="gap-1.5"
          >
            <span>Create &amp; continue</span>
            <ArrowRight className="h-3.5 w-3.5" />
          </Button>
        </div>
      }
    >
      <form
        id="quick-create-event-form"
        onSubmit={handleSubmit}
        className="space-y-4 font-sans text-xs"
      >
        {error && (
          <Alert variant="error" title="Could not create event">
            {error}
          </Alert>
        )}

        <Input
          label="Event name *"
          placeholder="e.g. Hackathon 2026"
          value={name}
          onChange={(e) => {
            setName(e.target.value);
            if (error) setError(null);
          }}
          disabled={isPending}
          required
          autoFocus
        />

        <Select
          label="Status *"
          value={status}
          onChange={(e) => setStatus(e.target.value as EventStatus)}
          options={STATUS_OPTIONS}
          disabled={isPending}
          className="h-9 text-xs"
        />

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <Input
            label="Start date & time *"
            type="datetime-local"
            value={startTime}
            onChange={(e) => {
              setStartTime(e.target.value);
              if (error) setError(null);
            }}
            disabled={isPending}
            required
          />
          <Input
            label="End date & time *"
            type="datetime-local"
            value={endTime}
            onChange={(e) => {
              setEndTime(e.target.value);
              if (error) setError(null);
            }}
            disabled={isPending}
            required
          />
        </div>

        {hasFestBounds && (
          <p className="text-[11px] text-[var(--ink-tertiary)]">
            Must fall within fest dates
            {festStartDate && festEndDate
              ? ` (${formatBound(festStartDate)} – ${formatBound(festEndDate)})`
              : festStartDate
                ? ` (from ${formatBound(festStartDate)})`
                : festEndDate
                  ? ` (until ${formatBound(festEndDate)})`
                  : ""}
            .
          </p>
        )}
      </form>
    </Dialog>
  );
}
