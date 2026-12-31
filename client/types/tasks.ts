export type TaskStatus = "todo" | "in_progress" | "done" | "cancelled";
export type TaskPriority = "low" | "medium" | "high" | "urgent";

export interface TaskAssigneeResponse {
  member_id: string;
  user_id?: string | null;
  email: string;
  name?: string | null;
  assigned_at: string;
}

export interface SubtaskResponse {
  id: string;
  task_id: string;
  title: string;
  is_completed: boolean;
  completed_at?: string | null;
  completed_by?: string | null;
  sort_order: number;
  created_at: string;
  updated_at: string;
}

export interface TaskResponse {
  id: string;
  fest_id: string;
  title: string;
  description: string;
  status: TaskStatus;
  priority: TaskPriority;
  deadline: string | null;
  linked_type?: string | null;
  linked_id?: string | null;
  completed_at?: string | null;
  completed_by?: string | null;
  created_by: string;
  assignees: TaskAssigneeResponse[];
  subtasks: SubtaskResponse[];
  comment_count: number;
  created_at: string;
  updated_at: string;
}

export interface TasksResponse {
  tasks: TaskResponse[];
  limit: number;
  offset: number;
}

export interface CreateTaskRequest {
  title: string;
  description?: string;
  status?: TaskStatus;
  priority?: TaskPriority;
  deadline?: string | null;
  linked_type?: string | null;
  linked_id?: string | null;
  assignee_member_ids?: string[];
}

export interface UpdateTaskRequest {
  title?: string;
  description?: string;
  status?: TaskStatus;
  priority?: TaskPriority;
  deadline?: string | null;
  assignee_member_ids?: string[];
}
