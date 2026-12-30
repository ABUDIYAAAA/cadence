-- Backfill default volunteer (is_organiser=true, fest.read) and participant (is_organiser=false, no perms) roles
INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
SELECT f.id, 'volunteer', TRUE, TRUE
FROM fests f
ON CONFLICT (fest_id, name) DO NOTHING;

INSERT INTO fest_group_permissions (group_id, permission_key)
SELECT g.id, 'fest.read'
FROM fest_permission_groups g
WHERE g.is_system = TRUE AND g.name = 'volunteer'
ON CONFLICT DO NOTHING;

INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser)
SELECT f.id, 'participant', TRUE, FALSE
FROM fests f
ON CONFLICT (fest_id, name) DO NOTHING;
