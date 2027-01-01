-- Allow releasing CanvasFlow forms solely to fest organisers (volunteers and above),
-- and allow granting explicit per-form read access to specific users (viewers).

ALTER TABLE canvasflow_forms
    DROP CONSTRAINT IF EXISTS canvasflow_forms_access_mode_check;

ALTER TABLE canvasflow_forms
    ADD CONSTRAINT canvasflow_forms_access_mode_check
    CHECK (access_mode IN ('public', 'signed_in', 'team', 'organisers'));

CREATE TABLE IF NOT EXISTS canvasflow_form_viewers (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fest_id    UUID NOT NULL REFERENCES fests(id) ON DELETE CASCADE,
    form_id    UUID NOT NULL REFERENCES canvasflow_forms(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    added_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (form_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_cf_form_viewers_form ON canvasflow_form_viewers (form_id);
CREATE INDEX IF NOT EXISTS idx_cf_form_viewers_user ON canvasflow_form_viewers (user_id);
