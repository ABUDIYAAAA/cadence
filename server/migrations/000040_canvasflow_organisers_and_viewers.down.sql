DROP TABLE IF EXISTS canvasflow_form_viewers;

UPDATE canvasflow_forms
SET access_mode = 'signed_in'
WHERE access_mode = 'organisers';

ALTER TABLE canvasflow_forms
    DROP CONSTRAINT IF EXISTS canvasflow_forms_access_mode_check;

ALTER TABLE canvasflow_forms
    ADD CONSTRAINT canvasflow_forms_access_mode_check
    CHECK (access_mode IN ('public', 'signed_in', 'team'));
