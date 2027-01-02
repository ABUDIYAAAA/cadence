DROP INDEX IF EXISTS idx_checkin_records_active;

-- Keep only the newest record per (gate_id, user_id) before restoring unconditional UNIQUE.
DELETE FROM checkin_records a
USING checkin_records b
WHERE a.gate_id = b.gate_id
  AND a.user_id = b.user_id
  AND a.ctid < b.ctid;

ALTER TABLE checkin_records
    ADD CONSTRAINT checkin_records_gate_id_user_id_key UNIQUE (gate_id, user_id);

CREATE INDEX idx_checkin_records_active
    ON checkin_records (gate_id, user_id)
    WHERE reversed_at IS NULL;
