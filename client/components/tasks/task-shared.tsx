"use client";

import React, { useMemo, useState } from "react";
import type { EventResponse } from "@/types/events";
import type { MemberResponse } from "@/types/fests";
import type {
  CreateTaskRequest,
  TaskPriority,
  TaskResponse,
  TaskStatus,
  UpdateTaskRequest,
} from "@/types/tasks";
import { apiErrorMessage } from "@/lib/utils";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";

export const TASK_STATUS_OPTIONS: Array<{ value: TaskStatus; label: string }> = [
  { value: "todo", label: "To do" },
  { value: "in_progress", label: "In progress" },
  { value: "done", label: "Done" },
  { value: "cancelled", label: "Cancelled" },
];

export const TASK_PRIORITY_OPTIONS: Array<{ value: TaskPriority; label: string }> = [
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
  { value: "urgent", label: "Urgent" },
];

export function statusLabel(status: TaskStatus): string {
  switch (status) {
    case "in_progress":
      return "In progress";
    case "done":
      return "Done";
    case "cancelled":
      return "Cancelled";
    default:
      return "To do";
  }
}

export function renderPriorityBadge(priority: TaskPriority) {
  switch (priority) {
    case "urgent":
      return (
        <Badge variant="coral" size="sm" className="capitalize">
          {priority}
        </Badge>
      );
    case "high":
      return (
        <Badge variant="amber" size="sm" className="capitalize">
          {priority}
        </Badge>
      );
    case "medium":
      return (
        <Badge variant="blue" size="sm" className="capitalize">
          {priority}
        </Badge>
      );
    default:
      return (
        <Badge variant="subtle" size="sm" className="capitalize">
          {priority}
        </Badge>
      );
  }
}

export function priorityDotClass(priority: TaskPriority): string {
  switch (priority) {
    case "urgent":
      return "bg-[var(--color-coral)]";
    case "high":
      return "bg-[var(--color-amber)]";
    case "medium":
      return "bg-[var(--color-blue)]";
    default:
      return "bg-[var(--ink-tertiary)]";
  }
}

export function toLocalDateTime(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function formatShortDeadline(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleDateString([], { month: "short", day: "numeric" });
}

export function isOverdue(task: TaskResponse): boolean {
  if (!task.deadline || task.status === "done" || task.status === "cancelled") {
    return false;
  }
  return new Date(task.deadline).getTime() < Date.now();
}

export function TaskFormDialog({
  open,
  task,
  defaultStatus = "todo",
  defaultDeadline = "",
  members,
  events,
  onClose,
  onCreate,
  onUpdate,
  isPending,
}: {
  open: boolean;
  task: TaskResponse | null;
  defaultStatus?: TaskStatus;
  defaultDeadline?: string;
  members: MemberResponse[];
  events: EventResponse[];
  onClose: () => void;
  onCreate: (payload: CreateTaskRequest) => Promise<unknown>;
  onUpdate: (taskId: string, payload: UpdateTaskRequest) => Promise<unknown>;
  isPending: boolean;
}) {
  return (
    <Dialog
      open={open}
      onClose={() => {
        if (!isPending) onClose();
      }}
      title={task ? "Edit Task" : "New Task"}
      description={
        task
          ? "Update details, deadline, assignee, or status."
          : "Create a fest-wide task and optionally link it to an event."
      }
      footer={
        <div className="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={onClose}
            disabled={isPending}
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant="primary"
            size="sm"
            form="fest-task-form"
            isLoading={isPending}
          >
            {task ? "Save changes" : "Create task"}
          </Button>
        </div>
      }
    >
      {open && (
        <TaskFormInner
          key={task?.id ?? `new-${defaultStatus}-${defaultDeadline}`}
          task={task}
          defaultStatus={defaultStatus}
          defaultDeadline={defaultDeadline}
          members={members}
          events={events}
          onClose={onClose}
          onCreate={onCreate}
          onUpdate={onUpdate}
          isPending={isPending}
        />
      )}
    </Dialog>
  );
}

function TaskFormInner({
  task,
  defaultStatus,
  defaultDeadline,
  members,
  events,
  onClose,
  onCreate,
  onUpdate,
  isPending,
}: {
  task: TaskResponse | null;
  defaultStatus: TaskStatus;
  defaultDeadline: string;
  members: MemberResponse[];
  events: EventResponse[];
  onClose: () => void;
  onCreate: (payload: CreateTaskRequest) => Promise<unknown>;
  onUpdate: (taskId: string, payload: UpdateTaskRequest) => Promise<unknown>;
  isPending: boolean;
}) {
  const [title, setTitle] = useState(task?.title ?? "");
  const [description, setDescription] = useState(task?.description ?? "");
  const [status, setStatus] = useState<TaskStatus>(task?.status ?? defaultStatus);
  const [priority, setPriority] = useState<TaskPriority>(
    task?.priority ?? "medium"
  );
  const [deadline, setDeadline] = useState(
    task ? toLocalDateTime(task.deadline) : defaultDeadline
  );
  const [assigneeId, setAssigneeId] = useState(
    task?.assignees[0]?.member_id ?? ""
  );
  const [eventId, setEventId] = useState(
    task?.linked_type === "event" ? (task.linked_id ?? "") : ""
  );
  const [error, setError] = useState<string | null>(null);

  const memberOptions = useMemo(
    () => [
      { value: "", label: "— Unassigned —" },
      ...members.map((m) => ({
        value: m.id,
        label: m.name ? `${m.name} (${m.email})` : m.email,
      })),
    ],
    [members]
  );

  const eventOptions = useMemo(
    () => [
      { value: "", label: "— General fest task —" },
      ...events.map((ev) => ({ value: ev.id, label: ev.name })),
    ],
    [events]
  );

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    const trimmedTitle = title.trim();
    if (trimmedTitle.length < 2) {
      setError("Task title must be at least 2 characters.");
      return;
    }

    const deadlineISO = deadline ? new Date(deadline).toISOString() : null;
    const assignees = assigneeId ? [assigneeId] : [];

    try {
      if (task) {
        await onUpdate(task.id, {
          title: trimmedTitle,
          description: description.trim(),
          status,
          priority,
          deadline: deadlineISO,
          assignee_member_ids: assignees,
        });
      } else {
        await onCreate({
          title: trimmedTitle,
          description: description.trim(),
          status,
          priority,
          deadline: deadlineISO,
          assignee_member_ids: assignees.length > 0 ? assignees : undefined,
          linked_type: eventId ? "event" : undefined,
          linked_id: eventId || undefined,
        });
      }
      onClose();
    } catch (err) {
      setError(apiErrorMessage(err, "Failed to save task."));
    }
  };

  return (
    <form
      id="fest-task-form"
      onSubmit={handleSubmit}
      className="space-y-3.5 font-sans text-xs"
    >
      {error && (
        <Alert variant="error" title="Could not save task">
          {error}
        </Alert>
      )}
      <Input
        label="Title *"
        placeholder="e.g. Finalize stage lighting vendor"
        value={title}
        onChange={(e) => setTitle(e.target.value)}
        disabled={isPending}
        required
        autoFocus
      />
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <Select
          label="Status"
          value={status}
          onChange={(e) => setStatus(e.target.value as TaskStatus)}
          options={TASK_STATUS_OPTIONS}
          disabled={isPending}
          className="h-9 text-xs"
        />
        <Select
          label="Priority"
          value={priority}
          onChange={(e) => setPriority(e.target.value as TaskPriority)}
          options={TASK_PRIORITY_OPTIONS}
          disabled={isPending}
          className="h-9 text-xs"
        />
      </div>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <Input
          label="Deadline (optional)"
          type="datetime-local"
          value={deadline}
          onChange={(e) => setDeadline(e.target.value)}
          disabled={isPending}
        />
        {members.length > 0 && (
          <Select
            label="Assignee (optional)"
            value={assigneeId}
            onChange={(e) => setAssigneeId(e.target.value)}
            options={memberOptions}
            disabled={isPending}
            className="h-9 text-xs"
          />
        )}
      </div>
      {!task && events.length > 0 && (
        <Select
          label="Link to event (optional)"
          value={eventId}
          onChange={(e) => setEventId(e.target.value)}
          options={eventOptions}
          disabled={isPending}
          className="h-9 text-xs"
        />
      )}
      <Textarea
        label="Description (optional)"
        rows={3}
        placeholder="Add context, links, or notes..."
        value={description}
        onChange={(e) => setDescription(e.target.value)}
        disabled={isPending}
      />
    </form>
  );
}
