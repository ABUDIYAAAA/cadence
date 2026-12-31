"use client";

import React from "react";
import {
  Calendar,
  CalendarDays,
  Check,
  Edit2,
  Plus,
  Trash2,
  User,
} from "lucide-react";
import type { TaskResponse } from "@/types/tasks";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import {
  formatShortDeadline,
  isOverdue,
  renderPriorityBadge,
  statusLabel,
} from "./task-shared";

export function TaskListView({
  tasks,
  eventNameById,
  emptyTitle,
  emptyDescription,
  onToggle,
  onEdit,
  onDelete,
  onCreate,
  deletingId,
}: {
  tasks: TaskResponse[];
  eventNameById: Map<string, string>;
  emptyTitle: string;
  emptyDescription: string;
  onToggle: (task: TaskResponse) => void;
  onEdit: (task: TaskResponse) => void;
  onDelete: (task: TaskResponse) => void;
  onCreate: () => void;
  deletingId: string | null;
}) {
  if (tasks.length === 0) {
    return (
      <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-8">
        <EmptyState
          title={emptyTitle}
          description={emptyDescription}
          action={
            <Button
              type="button"
              variant="primary"
              size="sm"
              onClick={onCreate}
              className="gap-1.5"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>New task</span>
            </Button>
          }
        />
      </div>
    );
  }

  return (
    <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] divide-y divide-[var(--card-line)] overflow-hidden">
      {tasks.map((task) => {
        const done = task.status === "done";
        const overdue = isOverdue(task);
        const eventName =
          task.linked_type === "event" && task.linked_id
            ? eventNameById.get(task.linked_id)
            : null;

        return (
          <div
            key={task.id}
            className="group flex items-start justify-between gap-3 px-4 py-3.5 hover:bg-[var(--card-solid-subtle)]/40 transition-colors"
          >
            <div className="flex items-start gap-3 min-w-0 flex-1">
              <button
                type="button"
                onClick={() => onToggle(task)}
                aria-label={
                  done
                    ? `Mark "${task.title}" as open`
                    : `Mark "${task.title}" as done`
                }
                className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors cursor-pointer ${
                  done
                    ? "border-[var(--color-emerald)] bg-[var(--color-emerald)] text-white"
                    : "border-[var(--card-line)] bg-[var(--card-solid-subtle)] hover:border-[var(--color-blue)]"
                }`}
              >
                {done && <Check className="h-3 w-3" />}
              </button>

              <div className="min-w-0 flex-1 space-y-1.5">
                <div className="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    onClick={() => onEdit(task)}
                    className={`text-left text-sm font-medium cursor-pointer hover:text-[var(--color-blue)] transition-colors ${
                      done
                        ? "line-through text-[var(--ink-tertiary)]"
                        : "text-[var(--ink-primary)]"
                    }`}
                  >
                    {task.title}
                  </button>
                  {renderPriorityBadge(task.priority)}
                  <Badge variant="subtle" size="sm">
                    {statusLabel(task.status)}
                  </Badge>
                </div>

                <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-[var(--ink-secondary)]">
                  {task.deadline && (
                    <span
                      className={`inline-flex items-center gap-1 tabular-nums ${
                        overdue ? "text-[var(--color-coral)] font-medium" : ""
                      }`}
                    >
                      <Calendar className="h-3 w-3" />
                      <span>
                        {formatShortDeadline(task.deadline)}
                        {overdue ? " (Overdue)" : ""}
                      </span>
                    </span>
                  )}

                  {eventName && (
                    <span className="inline-flex items-center gap-1">
                      <CalendarDays className="h-3 w-3 text-[var(--ink-tertiary)]" />
                      <span className="truncate max-w-[180px]">{eventName}</span>
                    </span>
                  )}

                  {task.assignees.length > 0 && (
                    <span className="inline-flex items-center gap-1">
                      <User className="h-3 w-3 text-[var(--ink-tertiary)]" />
                      <span className="truncate max-w-[220px]">
                        {task.assignees.map((a) => a.name || a.email).join(", ")}
                      </span>
                    </span>
                  )}
                </div>
              </div>
            </div>

            <div className="flex items-center gap-1 shrink-0 opacity-80 group-hover:opacity-100">
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={`Edit ${task.title}`}
                onClick={() => onEdit(task)}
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
                onClick={() => onDelete(task)}
                className="h-8 w-8 text-[var(--ink-tertiary)] hover:text-[var(--color-coral)] hover:bg-[var(--color-coral-dim)]"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        );
      })}
    </div>
  );
}
