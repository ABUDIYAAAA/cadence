-- SYS-HIGH-18: Durable per-user token_version for immediate revocation of stateless access JWTs.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS token_version INTEGER NOT NULL DEFAULT 1;
