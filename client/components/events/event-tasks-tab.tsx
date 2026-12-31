"use client";

import React, { useMemo, useState } from "react";
import {
  Calendar,
  Check,
  Edit2,
  Plus,
  Trash2,
  User,
} from "lucide-react";
import { useFestMembers } from "@/hooks/fests/use-fest-members";
import {
  useCreateEventTask,
  useDeleteEventTask,
  useEventTasks,
  useToggleEventTask,
  useUpdateEventTask,
} from "@/hooks/events/use-event-management";
import { useToast } from "@/providers/toast-provider";
import { apiErrorMessage } from "@/lib/utils";
import type { TaskPriority, TaskResponse, TaskStatus } from "@/types/tasks";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";

const STATUS_OPTIONS = [
  { value: "todo", label: "To do" },
  { value: "in_progress", label: "In progress" },
  { value: "done", label: "Done" },
  { value: "cancelled", label: "Cancelled" },
];

const PRIORITY_OPTIONS = [
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
  { value: "urgent", label: "Urgent" },
];

function toLocalDateTime(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function renderPriorityBadge(priority: TaskPriority) {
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

export function EventTasksTab({
  festSlug,
  eventId,
  canManage,
  canReadMembers,
}: {
  festSlug: string;
  eventId: string;
  canManage: boolean;
  canReadMembers: boolean;
}) {
  const toast = useToast();
  const {
    data: tasks = [],
    isLoading,
    isError,
    error,
    refetch,
  } = useEventTasks(festSlug, eventId);

  const { data: festMembers = [] } = useFestMembers(festSlug, {
    enabled: canManage && canReadMembers,
  });

  const createTask = useCreateEventTask(festSlug, eventId);
  const updateTask = useUpdateEventTask(festSlug, eventId);
  const toggleTask = useToggleEventTask(festSlug, eventId);
  const deleteTask = useDeleteEventTask(festSlug, eventId);

  const [filter, setFilter] = useState<"all" | "open" | "done">("all");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<TaskResponse | null>(null);
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [status, setStatus] = useState<TaskStatus>("todo");
  const [priority, setPriority] = useState<TaskPriority>("medium");
  const [deadline, setDeadline] = useState("");
  const [assigneeId, setAssigneeId] = useState("");
  const [formError, setFormError] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const assigneeOptions = useMemo(
    () => [
      { value: "", label: "— Unassigned —" },
      ...festMembers.map((m) => ({
        value: m.id,
        label: m.name ? `${m.name} (${m.email})` : m.email,
      })),
    ],
    [festMembers]
  );

  const counts = useMemo(() => {
    const done = tasks.filter((t) => t.status === "done").length;
    return { all: tasks.length, open: tasks.length - done, done };
  }, [tasks]);

  const visibleTasks = useMemo(() => {
    if (filter === "done") return tasks.filter((t) => t.status === "done");
    if (filter === "open") return tasks.filter((t) => t.status !== "done");
    return tasks;
  }, [tasks, filter]);

  const openCreate = () => {
    setEditing(null);
    setTitle("");
    setDescription("");
    setStatus("todo");
    setPriority("medium");
    setDeadline("");
    setAssigneeId("");
    setFormError(null);
    setDialogOpen(true);
  };

  const openEdit = (task: TaskResponse) => {
    setEditing(task);
    setTitle(task.title);
    setDescription(task.description ?? "");
    setStatus(task.status);
    setPriority(task.priority);
    setDeadline(toLocalDateTime(task.deadline));
    setAssigneeId(task.assignees[0]?.member_id ?? "");
    setFormError(null);
    setDialogOpen(true);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setFormError(null);

    const trimmedTitle = title.trim();
    if (trimmedTitle.length < 2) {
      setFormError("Task title must be at least 2 characters.");
      return;
    }

    const deadlineISO = deadline ? new Date(deadline).toISOString() : null;
    const assigneeIds = assigneeId ? [assigneeId] : [];

    try {
      if (editing) {
        await updateTask.mutateAsync({
          taskId: editing.id,
          payload: {
            title: trimmedTitle,
            description: description.trim(),
            status,
            priority,
            deadline: deadlineISO,
            assignee_member_ids: assigneeIds,
          },
        });
        toast.success(`Updated "${trimmedTitle}".`, "Task updated");
      } else {
        await createTask.mutateAsync({
          title: trimmedTitle,
          description: description.trim(),
          status,
          priority,
          deadline: deadlineISO,
          assignee_member_ids: assigneeIds.length > 0 ? assigneeIds : undefined,
        });
        toast.success(`Added "${trimmedTitle}".`, "Task created");
      }
      setDialogOpen(false);
    } catch (err) {
      setFormError(apiErrorMessage(err, "Failed to save task."));
    }
  };

  const handleToggle = async (task: TaskResponse) => {
    try {
      await toggleTask.mutateAsync(task.id);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to update task."), "Error");
    }
  };

  const handleDelete = async (task: TaskResponse) => {
    setDeletingId(task.id);
    try {
      await deleteTask.mutateAsync(task.id);
      toast.info(`Deleted "${task.title}".`);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to delete task."), "Error");
    } finally {
      setDeletingId(null);
    }
  };

  const isSaving = createTask.isPending || updateTask.isPending;

  return (
    <div className="space-y-5 font-sans">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-1.5">
          {(["all", "open", "done"] as const).map((key) => {
            const active = filter === key;
            return (
              <button
                key={key}
                type="button"
                onClick={() => setFilter(key)}
                className={`inline-flex items-center gap-1.5 h-8 px-2.5 rounded-[8px] text-xs font-medium capitalize border transition-colors cursor-pointer ${
                  active
                    ? "bg-[var(--card-solid)] text-[var(--ink-primary)] border-[var(--ink-primary)]/20 shadow-[var(--shadow-card)]"
                    : "bg-transparent text-[var(--ink-secondary)] border-transparent hover:bg-[var(--card-solid-subtle)] hover:text-[var(--ink-primary)]"
                }`}
              >
                <span>{key}</span>
                <span className="text-[11px] tabular-nums text-[var(--ink-tertiary)]">
                  {counts[key]}
                </span>
              </button>
            );
          })}
        </div>

        {canManage && (
          <Button
            type="button"
            variant="primary"
            size="sm"
            onClick={openCreate}
            className="h-9 px-4 text-xs gap-1.5 shrink-0"
          >
            <Plus className="h-3.5 w-3.5" />
            <span>Add task</span>
          </Button>
        )}
      </div>

      {isError && (
        <Alert variant="error" title="Could not load tasks">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>{apiErrorMessage(error, "Failed to load event tasks.")}</span>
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

      {/* Task List */}
      <section className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-5">
        {isLoading ? (
          <div className="space-y-2.5">
            {Array.from({ length: 3 }).map((_, i) => (
              <Skeleton key={i} className="h-14 w-full rounded-[12px]" />
            ))}
          </div>
        ) : visibleTasks.length === 0 ? (
          <EmptyState
            title={tasks.length === 0 ? "No tasks yet" : "No matching tasks"}
            description={
              tasks.length === 0
                ? "Create tasks linked to this event and assign them to organisers or volunteers."
                : "No tasks match the selected filter."
            }
            action={
              tasks.length === 0 && canManage ? (
                <Button
                  type="button"
                  variant="primary"
                  size="sm"
                  onClick={openCreate}
                  className="gap-1.5"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>Create first task</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="divide-y divide-[var(--card-line)] rounded-[12px] border border-[var(--card-line)]">
            {visibleTasks.map((task) => {
              const isDone = task.status === "done";
              return (
                <div
                  key={task.id}
                  className="flex items-start justify-between gap-3 px-4 py-3"
                >
                  <div className="flex items-start gap-3 min-w-0 flex-1">
                    <button
                      type="button"
                      onClick={() => void handleToggle(task)}
                      aria-label={
                        isDone ? `Mark "${task.title}" as open` : `Mark "${task.title}" as done`
                      }
                      className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors cursor-pointer ${
                        isDone
                          ? "border-[var(--color-emerald)] bg-[var(--color-emerald)] text-white"
                          : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] hover:border-[var(--color-blue)]"
                      }`}
                    >
                      {isDone && <Check className="h-3 w-3" />}
                    </button>

                    <div className="min-w-0 space-y-1 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span
                          className={`text-sm font-medium ${
                            isDone
                              ? "line-through text-[var(--ink-tertiary)]"
                              : "text-[var(--ink-primary)]"
                          }`}
                        >
                          {task.title}
                        </span>
                        {renderPriorityBadge(task.priority)}
                      </div>

                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--ink-secondary)]">
                        {task.deadline && (
                          <span className="inline-flex items-center gap-1 tabular-nums">
                            <Calendar className="h-3 w-3 text-[var(--ink-tertiary)]" />
                            <span>
                              {new Date(task.deadline).toLocaleDateString([], {
                                month: "short",
                                day: "numeric",
                              })}
                            </span>
                          </span>
                        )}
                        {task.assignees.length > 0 && (
                          <span className="inline-flex items-center gap-1">
                            <User className="h-3 w-3 text-[var(--ink-tertiary)]" />
                            <span>
                              {task.assignees
                                .map((a) => a.name || a.email)
                                .join(", ")}
                            </span>
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  {canManage && (
                    <div className="flex items-center gap-1 shrink-0">
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={`Edit ${task.title}`}
                        onClick={() => openEdit(task)}
                        className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--ink-primary)]"
                      >
                        <Edit2 className="h-3.5 w-3.5" />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={`Delete ${task.title}`}
                        disabled={deletingId === task.id}
                        isLoading={deletingId === task.id}
                        onClick={() => void handleDelete(task)}
                        className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)]"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Add / Edit Task Dialog */}
      <Dialog
        open={dialogOpen}
        onClose={() => {
          if (!isSaving) setDialogOpen(false);
        }}
        title={editing ? "Edit Task" : "Add Task"}
        description="This task is linked directly to this event."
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
              form="event-task-form"
              isLoading={isSaving}
            >
              {editing ? "Save changes" : "Add task"}
            </Button>
          </div>
        }
      >
        <form
          id="event-task-form"
          onSubmit={handleSubmit}
          className="space-y-3.5 font-sans text-xs"
        >
          {formError && (
            <Alert variant="error" title="Could not save task">
              {formError}
            </Alert>
          )}
          <Input
            label="Title *"
            placeholder="e.g. Confirm AV setup with auditorium"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            disabled={isSaving}
            required
          />
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Select
              label="Status"
              value={status}
              onChange={(e) => setStatus(e.target.value as TaskStatus)}
              options={STATUS_OPTIONS}
              disabled={isSaving}
              className="h-9 text-xs"
            />
            <Select
              label="Priority"
              value={priority}
              onChange={(e) => setPriority(e.target.value as TaskPriority)}
              options={PRIORITY_OPTIONS}
              disabled={isSaving}
              className="h-9 text-xs"
            />
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Input
              label="Deadline (optional)"
              type="datetime-local"
              value={deadline}
              onChange={(e) => setDeadline(e.target.value)}
              disabled={isSaving}
            />
            {canReadMembers && (
              <Select
                label="Assignee (optional)"
                value={assigneeId}
                onChange={(e) => setAssigneeId(e.target.value)}
                options={assigneeOptions}
                disabled={isSaving}
                className="h-9 text-xs"
              />
            )}
          </div>
          <Textarea
            label="Description (optional)"
            rows={3}
            placeholder="Additional details or checklist notes..."
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            disabled={isSaving}
          />
        </form>
      </Dialog>
    </div>
  );
}
