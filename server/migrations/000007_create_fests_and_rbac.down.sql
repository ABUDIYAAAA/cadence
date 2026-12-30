DROP TABLE IF EXISTS fest_member_groups;
DROP TABLE IF EXISTS fest_members;
DROP TABLE IF EXISTS fest_group_permissions;
DROP TABLE IF EXISTS fest_permission_groups;
DROP TABLE IF EXISTS permissions;
DROP TRIGGER IF EXISTS trg_fests_max_two_active ON fests;
DROP FUNCTION IF EXISTS fn_fests_enforce_max_two_active();
DROP TABLE IF EXISTS fests;
DROP TYPE IF EXISTS fest_status;
