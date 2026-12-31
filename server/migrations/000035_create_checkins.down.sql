DROP TABLE IF EXISTS checkin_records;
DROP TABLE IF EXISTS checkin_gates;

DELETE FROM fest_group_permissions WHERE permission_key IN ('fest.checkins.manage', 'fest.checkins.scan');
DELETE FROM permissions WHERE key IN ('fest.checkins.manage', 'fest.checkins.scan');
