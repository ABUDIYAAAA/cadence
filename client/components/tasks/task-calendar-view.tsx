"use client";

import React, { useMemo, useState } from "react";
import { ChevronLeft, ChevronRight, Plus } from "lucide-react";
import type { TaskResponse } from "@/types/tasks";
import { Button } from "@/components/ui/button";
import { priorityDotClass, renderPriorityBadge } from "./task-shared";

const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

function dateKey(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

export function TaskCalendarView({
  tasks,
  onEdit,
  onAddOnDate,
}: {
  tasks: TaskResponse[];
  onEdit: (task: TaskResponse) => void;
  onAddOnDate: (isoDateTimeLocal: string) => void;
}) {
  const [cursor, setCursor] = useState(() => {
    const now = new Date();
    return new Date(now.getFullYear(), now.getMonth(), 1);
  });

  const todayKey = dateKey(new Date());

  const { tasksByDay, unscheduled } = useMemo(() => {
    const byDay = new Map<string, TaskResponse[]>();
    const noDate: TaskResponse[] = [];
    for (const t of tasks) {
      if (!t.deadline) {
        noDate.push(t);
        continue;
      }
      const d = new Date(t.deadline);
      if (Number.isNaN(d.getTime())) {
        noDate.push(t);
        continue;
      }
      const k = dateKey(d);
      const list = byDay.get(k) ?? [];
      list.push(t);
      byDay.set(k, list);
    }
    return { tasksByDay: byDay, unscheduled: noDate };
  }, [tasks]);

  const calendarCells = useMemo(() => {
    const year = cursor.getFullYear();
    const month = cursor.getMonth();
    const firstDay = new Date(year, month, 1);
    const startOffset = firstDay.getDay();
    const daysInMonth = new Date(year, month + 1, 0).getDate();

    const cells: Array<{ date: Date; inMonth: boolean }> = [];
    // Leading days from previous month
    for (let i = startOffset - 1; i >= 0; i--) {
      cells.push({ date: new Date(year, month, -i), inMonth: false });
    }
    // Current month
    for (let d = 1; d <= daysInMonth; d++) {
      cells.push({ date: new Date(year, month, d), inMonth: true });
    }
    // Trailing days to complete 5 or 6 full weeks
    while (cells.length % 7 !== 0) {
      const nextIdx = cells.length - startOffset - daysInMonth + 1;
      cells.push({ date: new Date(year, month + 1, nextIdx), inMonth: false });
    }
    return cells;
  }, [cursor]);

  const monthLabel = cursor.toLocaleDateString([], {
    month: "long",
    year: "numeric",
  });

  const shiftMonth = (delta: number) => {
    setCursor((prev) => new Date(prev.getFullYear(), prev.getMonth() + delta, 1));
  };

  return (
    <div className="space-y-4 font-sans">
      <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] overflow-hidden">
        {/* Calendar Header */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--card-line)] px-4 py-3">
          <h2 className="text-sm font-semibold text-[var(--ink-primary)]">
            {monthLabel}
          </h2>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-8 px-2.5 text-xs"
              onClick={() => {
                const now = new Date();
                setCursor(new Date(now.getFullYear(), now.getMonth(), 1));
              }}
            >
              Today
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label="Previous month"
              className="h-8 w-8"
              onClick={() => shiftMonth(-1)}
            >
              <ChevronLeft className="h-4 w-4" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label="Next month"
              className="h-8 w-8"
              onClick={() => shiftMonth(1)}
            >
              <ChevronRight className="h-4 w-4" />
            </Button>
          </div>
        </div>

        {/* Weekday Row */}
        <div className="grid grid-cols-7 border-b border-[var(--card-line)] bg-[var(--card-solid-subtle)]/60">
          {WEEKDAYS.map((day) => (
            <div
              key={day}
              className="px-2 py-2 text-center text-[11px] font-semibold text-[var(--ink-secondary)]"
            >
              {day}
            </div>
          ))}
        </div>

        {/* Day Grid */}
        <div className="grid grid-cols-7 divide-x divide-y divide-[var(--card-line)]">
          {calendarCells.map(({ date, inMonth }) => {
            const key = dateKey(date);
            const isToday = key === todayKey;
            const dayTasks = tasksByDay.get(key) ?? [];

            return (
              <div
                key={key}
                className={`group min-h-[104px] p-1.5 flex flex-col gap-1 transition-colors ${
                  inMonth
                    ? "bg-[var(--card-solid)]"
                    : "bg-[var(--card-solid-subtle)]/35"
                }`}
              >
                <div className="flex items-center justify-between px-0.5">
                  <span
                    className={`inline-flex h-6 min-w-[24px] items-center justify-center rounded-full px-1 text-[11px] font-medium tabular-nums ${
                      isToday
                        ? "bg-[var(--color-blue)] text-white font-semibold"
                        : inMonth
                          ? "text-[var(--ink-primary)]"
                          : "text-[var(--ink-tertiary)]"
                    }`}
                  >
                    {date.getDate()}
                  </span>
                  <button
                    type="button"
                    aria-label={`Add task on ${key}`}
                    onClick={() => onAddOnDate(`${key}T12:00`)}
                    className="opacity-0 group-hover:opacity-100 flex h-5 w-5 items-center justify-center rounded-[5px] text-[var(--ink-tertiary)] hover:bg-[var(--card-solid-subtle)] hover:text-[var(--ink-primary)] transition-opacity cursor-pointer"
                  >
                    <Plus className="h-3 w-3" />
                  </button>
                </div>

                <div className="space-y-1">
                  {dayTasks.slice(0, 3).map((task) => (
                    <button
                      key={task.id}
                      type="button"
                      onClick={() => onEdit(task)}
                      className="w-full flex items-center gap-1.5 rounded-[5px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/70 px-1.5 py-0.5 text-left text-[11px] hover:border-[var(--color-blue)]/50 transition-colors cursor-pointer"
                    >
                      <span
                        className={`h-1.5 w-1.5 shrink-0 rounded-full ${priorityDotClass(task.priority)}`}
                      />
                      <span
                        className={`truncate ${
                          task.status === "done"
                            ? "line-through text-[var(--ink-tertiary)]"
                            : "text-[var(--ink-primary)]"
                        }`}
                      >
                        {task.title}
                      </span>
                    </button>
                  ))}
                  {dayTasks.length > 3 && (
                    <p className="px-1 text-[10px] font-medium text-[var(--ink-tertiary)]">
                      +{dayTasks.length - 3} more
                    </p>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Unscheduled Strip */}
      {unscheduled.length > 0 && (
        <div className="rounded-[16px] border border-[var(--card-line)] bg-[var(--card-solid)] p-4 space-y-2.5">
          <div className="flex items-center justify-between">
            <h3 className="text-xs font-semibold text-[var(--ink-primary)]">
              Unscheduled ({unscheduled.length})
            </h3>
            <span className="text-[11px] text-[var(--ink-tertiary)]">
              Tasks without a deadline
            </span>
          </div>
          <div className="flex flex-wrap gap-2">
            {unscheduled.map((task) => (
              <button
                key={task.id}
                type="button"
                onClick={() => onEdit(task)}
                className="inline-flex items-center gap-2 rounded-[8px] border border-[var(--card-line)] bg-[var(--card-solid-subtle)]/50 px-2.5 py-1.5 text-xs hover:border-[var(--color-blue)]/50 transition-colors cursor-pointer"
              >
                <span
                  className={
                    task.status === "done"
                      ? "line-through text-[var(--ink-tertiary)]"
                      : "text-[var(--ink-primary)]"
                  }
                >
                  {task.title}
                </span>
                {renderPriorityBadge(task.priority)}
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
