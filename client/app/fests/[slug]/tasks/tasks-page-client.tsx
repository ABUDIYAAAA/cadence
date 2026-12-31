"use client";

import React, { useMemo, useState } from "react";
import {
  Calendar,
  Columns3,
  List,
  Plus,
  RefreshCw,
  Search,
  UserCheck,
  X,
} from "lucide-react";
import { useFestWorkspace } from "@/providers/fest-workspace-provider";
import { useToast } from "@/providers/toast-provider";
import { useFestMembers } from "@/hooks/fests/use-fest-members";
import { useFestEvents } from "@/hooks/events/use-events";
import {
  useCreateFestTask,
  useDeleteFestTask,
  useFestTasks,
  useToggleFestTask,
  useUpdateFestTask,
} from "@/hooks/tasks/use-tasks";
import { apiErrorMessage } from "@/lib/utils";
import type {
  CreateTaskRequest,
  TaskPriority,
  TaskResponse,
  TaskStatus,
  UpdateTaskRequest,
} from "@/types/tasks";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { AdminTablePageSkeleton, Skeleton } from "@/components/ui/skeleton";
import { TaskListView } from "@/components/tasks/task-list-view";
import { TaskKanbanView } from "@/components/tasks/task-kanban-view";
import { TaskCalendarView } from "@/components/tasks/task-calendar-view";
import { TaskFormDialog } from "@/components/tasks/task-shared";

type TaskViewTab = "mine" | "all" | "calendar" | "kanban";

const PRIORITY_FILTER_OPTIONS = [
  { value: "", label: "All priorities" },
  { value: "urgent", label: "Urgent" },
  { value: "high", label: "High" },
  { value: "medium", label: "Medium" },
  { value: "low", label: "Low" },
];

export default function TasksPageClient() {
  const toast = useToast();
  const {
    slug,
    fest,
    isLoading: workspaceLoading,
    canReadMembers,
    canReadEvents,
  } = useFestWorkspace();

  const [activeTab, setActiveTab] = useState<TaskViewTab>("mine");
  const [searchQuery, setSearchQuery] = useState("");
  const [priorityFilter, setPriorityFilter] = useState<"" | TaskPriority>("");

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editingTask, setEditingTask] = useState<TaskResponse | null>(null);
  const [defaultStatus, setDefaultStatus] = useState<TaskStatus>("todo");
  const [defaultDeadline, setDefaultDeadline] = useState("");
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const {
    data: myTasks = [],
    isLoading: mineLoading,
    isFetching: mineFetching,
    isError: mineError,
    error: mineErr,
    refetch: refetchMine,
  } = useFestTasks(slug, { mine: true, enabled: Boolean(fest) });

  const {
    data: allTasks = [],
    isLoading: allLoading,
    isFetching: allFetching,
    isError: allError,
    error: allErr,
    refetch: refetchAll,
  } = useFestTasks(slug, { mine: false, enabled: Boolean(fest) });

  const { data: members = [] } = useFestMembers(slug, {
    enabled: Boolean(fest) && canReadMembers,
  });

  const { data: events = [] } = useFestEvents(slug, {
    enabled: Boolean(fest) && canReadEvents,
  });

  const createTask = useCreateFestTask(slug);
  const updateTask = useUpdateFestTask(slug);
  const toggleTask = useToggleFestTask(slug);
  const deleteTask = useDeleteFestTask(slug);

  const eventNameById = useMemo(
    () => new Map(events.map((ev) => [ev.id, ev.name])),
    [events]
  );

  const sourceTasks = activeTab === "mine" ? myTasks : allTasks;

  const filteredTasks = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return sourceTasks.filter((task) => {
      if (priorityFilter && task.priority !== priorityFilter) return false;
      if (!q) return true;
      return (
        task.title.toLowerCase().includes(q) ||
        task.description.toLowerCase().includes(q) ||
        task.assignees.some(
          (a) =>
            (a.name ?? "").toLowerCase().includes(q) ||
            a.email.toLowerCase().includes(q)
        )
      );
    });
  }, [sourceTasks, searchQuery, priorityFilter]);

  if (workspaceLoading || !fest) {
    return <AdminTablePageSkeleton />;
  }

  const isLoading = activeTab === "mine" ? mineLoading : allLoading;
  const isFetching = mineFetching || allFetching;
  const isError = activeTab === "mine" ? mineError : allError;
  const error = activeTab === "mine" ? mineErr : allErr;

  const refetch = () => {
    void refetchMine();
    void refetchAll();
  };

  const openCreate = (status: TaskStatus = "todo", deadline = "") => {
    setEditingTask(null);
    setDefaultStatus(status);
    setDefaultDeadline(deadline);
    setDialogOpen(true);
  };

  const openEdit = (task: TaskResponse) => {
    setEditingTask(task);
    setDefaultStatus(task.status);
    setDefaultDeadline("");
    setDialogOpen(true);
  };

  const handleCreate = async (payload: CreateTaskRequest) => {
    const created = await createTask.mutateAsync(payload);
    toast.success(`Created "${created.title}".`, "Task created");
  };

  const handleUpdate = async (taskId: string, payload: UpdateTaskRequest) => {
    const updated = await updateTask.mutateAsync({ taskId, payload });
    toast.success(`Updated "${updated.title}".`, "Task updated");
  };

  const handleToggle = async (task: TaskResponse) => {
    try {
      await toggleTask.mutateAsync(task.id);
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to update task."), "Error");
    }
  };

  const handleMoveStatus = async (taskId: string, nextStatus: TaskStatus) => {
    try {
      await updateTask.mutateAsync({ taskId, payload: { status: nextStatus } });
    } catch (err) {
      toast.error(apiErrorMessage(err, "Failed to move task."), "Error");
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

  const tabs: Array<{
    key: TaskViewTab;
    label: string;
    icon: React.ComponentType<{ className?: string }>;
    count?: number;
  }> = [
    { key: "mine", label: "My Tasks", icon: UserCheck, count: myTasks.length },
    { key: "all", label: "All Tasks", icon: List, count: allTasks.length },
    { key: "calendar", label: "Calendar", icon: Calendar },
    { key: "kanban", label: "Kanban", icon: Columns3 },
  ];

  return (
    <div className="space-y-5 font-sans">
      {/* Header */}
      <header className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <h1 className="text-xl sm:text-2xl font-bold tracking-tight text-[var(--ink-primary)]">
            Tasks
          </h1>
          <p className="text-sm text-[var(--ink-secondary)] mt-1">
            Track fest-wide work across lists, calendar deadlines, and the
            kanban board for {fest.name}.
          </p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <Button
            variant="ghost"
            size="icon"
            onClick={refetch}
            disabled={isFetching}
            aria-label="Refresh tasks"
            title="Refresh tasks"
            className="h-9 w-9"
          >
            <RefreshCw
              className={`h-4 w-4 ${isFetching ? "animate-spin" : ""}`}
            />
          </Button>
          <Button
            variant="primary"
            size="sm"
            onClick={() => openCreate("todo")}
            className="h-9 px-4 text-xs gap-1.5 font-semibold"
          >
            <Plus className="h-3.5 w-3.5" />
            <span>New task</span>
          </Button>
        </div>
      </header>

      {/* View Tabs */}
      <nav
        aria-label="Task views"
        className="flex items-center gap-1 overflow-x-auto border-b border-[var(--card-line)]"
      >
        {tabs.map((tab) => {
          const Icon = tab.icon;
          const active = activeTab === tab.key;
          return (
            <button
              key={tab.key}
              type="button"
              onClick={() => setActiveTab(tab.key)}
              className={`relative inline-flex items-center gap-1.5 whitespace-nowrap px-3.5 py-2.5 text-xs font-medium transition-colors cursor-pointer ${
                active
                  ? "text-[var(--ink-primary)]"
                  : "text-[var(--ink-secondary)] hover:text-[var(--ink-primary)]"
              }`}
            >
              <Icon className="h-3.5 w-3.5" />
              <span>{tab.label}</span>
              {tab.count !== undefined && (
                <span className="text-[11px] tabular-nums text-[var(--ink-tertiary)]">
                  {tab.count}
                </span>
              )}
              {active && (
                <span className="absolute inset-x-0 bottom-0 h-0.5 rounded-full bg-[var(--ink-primary)]" />
              )}
            </button>
          );
        })}
      </nav>

      {/* Search + Priority Filter */}
      {sourceTasks.length > 0 && (
        <div className="flex flex-col sm:flex-row sm:items-center gap-3">
          <div className="relative flex-1 max-w-sm">
            <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--ink-tertiary)]" />
            <Input
              placeholder="Search tasks or assignees..."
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

          <div className="w-full sm:w-44">
            <Select
              aria-label="Filter by priority"
              value={priorityFilter}
              onChange={(e) =>
                setPriorityFilter(e.target.value as "" | TaskPriority)
              }
              options={PRIORITY_FILTER_OPTIONS}
              className="h-9 text-xs"
            />
          </div>
        </div>
      )}

      {/* Error */}
      {isError && (
        <Alert variant="error" title="Could not load tasks">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
            <span>{apiErrorMessage(error, "Failed to fetch tasks.")}</span>
            <Button
              variant="outline"
              size="sm"
              onClick={refetch}
              className="h-8 px-3 text-xs shrink-0"
            >
              Try again
            </Button>
          </div>
        </Alert>
      )}

      {/* Active View */}
      {isLoading && sourceTasks.length === 0 ? (
        <div className="space-y-3">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-16 w-full rounded-[14px]" />
          ))}
        </div>
      ) : activeTab === "mine" ? (
        <TaskListView
          tasks={filteredTasks}
          eventNameById={eventNameById}
          emptyTitle={
            myTasks.length === 0 ? "No tasks assigned to you" : "No matching tasks"
          }
          emptyDescription={
            myTasks.length === 0
              ? "Tasks assigned to you will show up here. Create one or switch to All Tasks."
              : "No tasks match your current search or priority filter."
          }
          onToggle={(t) => void handleToggle(t)}
          onEdit={openEdit}
          onDelete={(t) => void handleDelete(t)}
          onCreate={() => openCreate("todo")}
          deletingId={deletingId}
        />
      ) : activeTab === "all" ? (
        <TaskListView
          tasks={filteredTasks}
          eventNameById={eventNameById}
          emptyTitle={
            allTasks.length === 0 ? "No tasks yet" : "No matching tasks"
          }
          emptyDescription={
            allTasks.length === 0
              ? "Create your first fest task and assign it to teammates or link it to an event."
              : "No tasks match your current search or priority filter."
          }
          onToggle={(t) => void handleToggle(t)}
          onEdit={openEdit}
          onDelete={(t) => void handleDelete(t)}
          onCreate={() => openCreate("todo")}
          deletingId={deletingId}
        />
      ) : activeTab === "calendar" ? (
        <TaskCalendarView
          tasks={filteredTasks}
          onEdit={openEdit}
          onAddOnDate={(dt) => openCreate("todo", dt)}
        />
      ) : (
        <TaskKanbanView
          tasks={filteredTasks}
          eventNameById={eventNameById}
          onMoveStatus={(id, status) => void handleMoveStatus(id, status)}
          onEdit={openEdit}
          onQuickAdd={(status) => openCreate(status)}
        />
      )}

      {/* Shared Create / Edit Dialog */}
      <TaskFormDialog
        open={dialogOpen}
        task={editingTask}
        defaultStatus={defaultStatus}
        defaultDeadline={defaultDeadline}
        members={members}
        events={events}
        onClose={() => setDialogOpen(false)}
        onCreate={handleCreate}
        onUpdate={handleUpdate}
        isPending={createTask.isPending || updateTask.isPending}
      />
    </div>
  );
}
