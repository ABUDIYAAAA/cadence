DROP INDEX IF EXISTS idx_refresh_tokens_kael_sid;
ALTER TABLE refresh_tokens DROP COLUMN IF EXISTS kael_sid;

DROP INDEX IF EXISTS idx_users_kael_sub;
ALTER TABLE users DROP COLUMN IF EXISTS kael_sub;
