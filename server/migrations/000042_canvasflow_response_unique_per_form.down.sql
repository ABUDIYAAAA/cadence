ALTER TABLE canvasflow_responses
    DROP CONSTRAINT IF EXISTS canvasflow_responses_form_remote_response_key;

ALTER TABLE canvasflow_responses
    ADD CONSTRAINT canvasflow_responses_remote_response_id_key
    UNIQUE (remote_response_id);
