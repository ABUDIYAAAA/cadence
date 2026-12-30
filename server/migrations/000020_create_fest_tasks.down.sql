DROP TABLE IF EXISTS fest_task_comments;
DROP TABLE IF EXISTS fest_task_subtasks;
DROP TABLE IF EXISTS fest_task_assignees;
DROP TABLE IF EXISTS fest_tasks;

DELETE FROM permissions WHERE key IN (
    'fest.tasks.read', 'fest.tasks.create', 'fest.tasks.update', 'fest.tasks.delete'
);
