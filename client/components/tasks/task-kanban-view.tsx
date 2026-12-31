"use client";

import React, { useMemo, useState } from "react";
import { Calendar, Plus, User } from "lucide-react";
import type { TaskResponse, TaskStatus } from "@/types/tasks";
import {
  formatShortDeadline,
  isOverdue,
  renderPriorityBadge,
} from "./task-shared";

const COLUMNS: Array<{ status: TaskStatus; title: string; dot: string }> = [
  { status: "todo", title: "To do", dot: "bg-[var(--ink-tertiary)]" },
  { status: "in_progress", title: "In progress", dot: "bg-[var(--color-blue)]" },
  { status: "done", title: "Done", dot: "bg-[var(--color-emerald)]" },
  { status: "cancelled", title: "Cancelled", dot: "bg-[var(--color-coral)]/70" },
];

export function TaskKanbanView({
  tasks,
  eventNameById,
  onMoveStatus,
  onEdit,
  onQuickAdd,
}: {
  tasks: TaskResponse[];
  eventNameById: Map<string, string>;
  onMoveStatus: (taskId: string, nextStatus: TaskStatus) => void;
  onEdit: (task: TaskResponse) => void;
  onQuickAdd: (status: TaskStatus) => void;
}) {
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [hoverCol, setHoverCol] = useState<TaskStatus | null>(null);

  const grouped = useMemo(() => {
    const map: Record<TaskStatus, TaskResponse[]> = {
      todo: [],
      in_progress: [],
      done: [],
      cancelled: [],
    };
    for (const t of tasks) {
      if (t.status in map) {
        map[t.status].push(t);
      } else {
        map.todo.push(t);
      }
    }
    return map;
  }, [tasks]);

  const handleDrop = (colStatus: TaskStatus, e: React.DragEvent) => {
    e.preventDefault();
    const droppedId = e.dataTransfer.getData("text/plain") || draggingId;
    setDraggingId(null);
    setHoverCol(null);
    if (!droppedId) return;
    const task = tasks.find((t) => t.id === droppedId);
    if (!task || task.status === colStatus) return;
    onMoveStatus(droppedId, colStatus);
  };

  return (
    <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-4 items-start font-sans">
      {COLUMNS.map((col) => {
        const colTasks = grouped[col.status];
        const isOver = hoverCol === col.status;

        return (
          <div
            key={col.status}
            onDragOver={(e) => {
              e.preventDefault();
              if (hoverCol !== col.status) setHoverCol(col.status);
            }}
            onDragLeave={() => {
              if (hoverCol === col.status) setHoverCol(null);
            }}
            onDrop={(e) => handleDrop(col.status, e)}
            className={`flex flex-col rounded-[14px] border p-3 min-h-[260px] transition-colors ${
              isOver
                ? "border-[var(--color-blue)] bg-[var(--color-blue-dim)]/30"
                : "border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50"
            }`}
          >
            {/* Column Header */}
            <div className="flex items-center justify-between gap-2 px-1 pb-2.5">
              <div className="flex items-center gap-2">
                <span className={`h-2 w-2 rounded-full ${col.dot}`} />
                <h3 className="text-xs font-semibold text-[var(--ink-primary)]">
                  {col.title}
                </h3>
                <span className="text-[11px] tabular-nums text-[var(--ink-tertiary)]">
                  {colTasks.length}
                </span>
              </div>

              <button
                type="button"
                onClick={() => onQuickAdd(col.status)}
                aria-label={`Add task to ${col.title}`}
                className="flex h-6 w-6 items-center justify-center rounded-[6px] text-[var(--ink-tertiary)] hover:bg-[var(--card-solid)] hover:text-[var(--ink-primary)] transition-colors cursor-pointer"
              >
                <Plus className="h-3.5 w-3.5" />
              </button>
            </div>

            {/* Cards */}
            <div className="space-y-2 flex-1">
              {colTasks.length === 0 ? (
                <div className="rounded-[10px] border border-dashed border-[var(--card-line)] px-3 py-6 text-center text-[11px] text-[var(--ink-tertiary)]">
                  Drop tasks here
                </div>
              ) : (
                colTasks.map((task) => {
                  const overdue = isOverdue(task);
                  const eventName =
                    task.linked_type === "event" && task.linked_id
                      ? eventNameById.get(task.linked_id)
                      : null;

                  return (
                    <div
                      key={task.id}
                      draggable
                      onDragStart={(e) => {
                        setDraggingId(task.id);
                        e.dataTransfer.setData("text/plain", task.id);
                        e.dataTransfer.effectAllowed = "move";
                      }}
                      onDragEnd={() => {
                        setDraggingId(null);
                        setHoverCol(null);
                      }}
                      onClick={() => onEdit(task)}
                      role="button"
                      tabIndex={0}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          onEdit(task);
                        }
                      }}
                      className={`rounded-[10px] border border-[var(--card-line)] bg-[var(--card-solid)] p-3 space-y-2.5 shadow-[var(--shadow-card)] hover:border-[var(--ink-tertiary)]/60 transition-[border-color,opacity,transform] cursor-grab active:cursor-grabbing ${
                        draggingId === task.id ? "opacity-50" : ""
                      }`}
                    >
                      <p
                        className={`text-xs font-medium leading-snug ${
                          task.status === "done"
                            ? "line-through text-[var(--ink-tertiary)]"
                            : "text-[var(--ink-primary)]"
                        }`}
                      >
                        {task.title}
                      </p>

                      <div className="flex flex-wrap items-center gap-1.5">
                        {renderPriorityBadge(task.priority)}
                        {eventName && (
                          <span className="inline-flex items-center rounded-[5px] bg-[var(--card-solid-subtle)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--ink-secondary)] truncate max-w-[140px]">
                            {eventName}
                          </span>
                        )}
                      </div>

                      {(task.deadline || task.assignees.length > 0) && (
                        <div className="flex items-center justify-between gap-2 pt-1 text-[11px] text-[var(--ink-secondary)]">
                          {task.deadline ? (
                            <span
                              className={`inline-flex items-center gap-1 tabular-nums ${
                                overdue
                                  ? "text-[var(--color-coral)] font-medium"
                                  : ""
                              }`}
                            >
                              <Calendar className="h-3 w-3" />
                              <span>{formatShortDeadline(task.deadline)}</span>
                            </span>
                          ) : (
                            <span />
                          )}

                          {task.assignees.length > 0 && (
                            <span className="inline-flex items-center gap-1 truncate max-w-[120px]">
                              <User className="h-3 w-3 shrink-0 text-[var(--ink-tertiary)]" />
                              <span className="truncate">
                                {task.assignees[0].name ||
                                  task.assignees[0].email}
                              </span>
                            </span>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}
