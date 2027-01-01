ALTER TABLE canvasflow_responses
    DROP CONSTRAINT IF EXISTS canvasflow_responses_remote_response_id_key;

ALTER TABLE canvasflow_responses
    ADD CONSTRAINT canvasflow_responses_form_remote_response_key
    UNIQUE (form_id, remote_response_id);
