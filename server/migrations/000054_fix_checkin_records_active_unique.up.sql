-- Replace unconditional UNIQUE (gate_id, user_id) from 000035 with a partial UNIQUE index
-- over active (non-reversed) rows so reversed check-ins never block re-check-in (V2-CRIT-03).
ALTER TABLE checkin_records
    DROP CONSTRAINT IF EXISTS checkin_records_gate_id_user_id_key;

DROP INDEX IF EXISTS idx_checkin_records_active;

CREATE UNIQUE INDEX idx_checkin_records_active
    ON checkin_records (gate_id, user_id)
    WHERE reversed_at IS NULL;
