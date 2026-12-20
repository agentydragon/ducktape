-- +goose Up
CREATE TABLE github_pr_api_budget (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    request_clock timestamptz,
    blocked_until timestamptz,
    PRIMARY KEY (app_id, installation_id)
);
