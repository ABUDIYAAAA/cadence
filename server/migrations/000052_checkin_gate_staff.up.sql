CREATE TABLE IF NOT EXISTS checkin_gate_staff (
    gate_id     UUID NOT NULL REFERENCES checkin_gates(id) ON DELETE CASCADE,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    assigned_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    assigned_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gate_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_checkin_gate_staff_user
    ON checkin_gate_staff (user_id);
