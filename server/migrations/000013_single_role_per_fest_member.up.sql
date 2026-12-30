-- Enforce at most one permission group (role) per fest member at a time.

-- Deduplicate any existing multi-role assignments (preferring owner, then organiser).
WITH ranked AS (
    SELECT mg.member_id,
           mg.group_id,
           ROW_NUMBER() OVER (
               PARTITION BY mg.member_id
               ORDER BY (g.is_system AND g.name = 'owner') DESC, g.is_organiser DESC, g.created_at ASC
           ) AS rn
    FROM fest_member_groups mg
    JOIN fest_permission_groups g ON g.id = mg.group_id
)
DELETE FROM fest_member_groups mg
USING ranked r
WHERE mg.member_id = r.member_id
  AND mg.group_id = r.group_id
  AND r.rn > 1;

ALTER TABLE fest_member_groups
    ADD CONSTRAINT uq_fest_member_groups_member_id UNIQUE (member_id);
