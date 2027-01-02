-- +goose Up
CREATE INDEX session_history_summary_executor_environment_uids_idx
    ON session_history_summary USING gin (executor_environment_uids);
