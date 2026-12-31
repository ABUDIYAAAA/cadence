DROP TABLE IF EXISTS canvasflow_responses;
DROP TABLE IF EXISTS canvasflow_webhook_events;
DROP TABLE IF EXISTS canvasflow_forms;
DROP TABLE IF EXISTS canvasflow_connections;

DELETE FROM fest_group_permissions WHERE permission_key IN ('fest.forms.read', 'fest.forms.manage');
DELETE FROM fest_permissions WHERE key IN ('fest.forms.read', 'fest.forms.manage');
