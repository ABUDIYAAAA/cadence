ALTER TABLE events
    DROP COLUMN IF EXISTS banner_job_id;

ALTER TABLE fest_sponsors
    DROP COLUMN IF EXISTS logo_job_id;

ALTER TABLE fests
    DROP COLUMN IF EXISTS logo_job_id;
