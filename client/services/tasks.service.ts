import { apiClient } from "@/lib/api-client";
import type {
  CreateTaskRequest,
  TaskResponse,
  TasksResponse,
  UpdateTaskRequest,
} from "@/types/tasks";

function festTasksPath(festSlug: string): string {
  return `/fests/${encodeURIComponent(festSlug)}/tasks`;
}

export const tasksService = {
  async list(
    festSlug: string,
    params?: {
      status?: string;
      priority?: string;
      linked_type?: string;
      linked_id?: string;
      assignee_member_id?: string;
      mine?: boolean;
      limit?: number;
      offset?: number;
    }
  ): Promise<TasksResponse> {
    const { data } = await apiClient.get<TasksResponse>(
      festTasksPath(festSlug),
      { params }
    );
    return data;
  },

  async create(
    festSlug: string,
    payload: CreateTaskRequest
  ): Promise<TaskResponse> {
    const { data } = await apiClient.post<TaskResponse>(
      festTasksPath(festSlug),
      payload
    );
    return data;
  },

  async update(
    festSlug: string,
    taskId: string,
    payload: UpdateTaskRequest
  ): Promise<TaskResponse> {
    const { data } = await apiClient.patch<TaskResponse>(
      `${festTasksPath(festSlug)}/${encodeURIComponent(taskId)}`,
      payload
    );
    return data;
  },

  async toggle(festSlug: string, taskId: string): Promise<TaskResponse> {
    const { data } = await apiClient.post<TaskResponse>(
      `${festTasksPath(festSlug)}/${encodeURIComponent(taskId)}/toggle`
    );
    return data;
  },

  async remove(festSlug: string, taskId: string): Promise<void> {
    await apiClient.delete(
      `${festTasksPath(festSlug)}/${encodeURIComponent(taskId)}`
    );
  },
};
