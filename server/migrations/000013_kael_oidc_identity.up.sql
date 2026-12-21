-- Add Kael OIDC identity subject on users and Kael session ID on refresh_tokens
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS kael_sub VARCHAR(255) NULL UNIQUE;

CREATE INDEX IF NOT EXISTS idx_users_kael_sub ON users(kael_sub);

ALTER TABLE refresh_tokens
    ADD COLUMN IF NOT EXISTS kael_sid VARCHAR(255) NULL;

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_kael_sid ON refresh_tokens(kael_sid);
