-- Revert SYS-HIGH-18 users.token_version column.

ALTER TABLE users
    DROP COLUMN IF EXISTS token_version;
