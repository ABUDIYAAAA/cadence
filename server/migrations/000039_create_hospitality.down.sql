DROP TABLE IF EXISTS hospitality_budget_items;
DROP TABLE IF EXISTS hospitality_guest_timeline;
DROP TABLE IF EXISTS hospitality_guest_pocs;
DROP TABLE IF EXISTS hospitality_guests;

DELETE FROM fest_group_permissions
WHERE permission_key IN ('fest.hospitality.manage', 'fest.hospitality.coordinate');

DELETE FROM permissions
WHERE key IN ('fest.hospitality.manage', 'fest.hospitality.coordinate');
