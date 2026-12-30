-- Guard asynchronous media workers against out-of-order overwrites using per-entity job IDs.

ALTER TABLE fests
    ADD COLUMN IF NOT EXISTS logo_job_id UUID NULL;

ALTER TABLE fest_sponsors
    ADD COLUMN IF NOT EXISTS logo_job_id UUID NULL;

ALTER TABLE events
    ADD COLUMN IF NOT EXISTS banner_job_id UUID NULL;
