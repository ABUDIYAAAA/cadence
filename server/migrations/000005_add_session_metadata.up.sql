-- Optional metadata so users can identify active sessions in session management UI
ALTER TABLE refresh_tokens
    ADD COLUMN IF NOT EXISTS user_agent TEXT NULL,
    ADD COLUMN IF NOT EXISTS ip_address VARCHAR(45) NULL;
