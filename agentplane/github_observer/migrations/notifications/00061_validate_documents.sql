-- +goose NO TRANSACTION
-- +goose Up
-- Validate with ordinary readers and writers still active. Each successful
-- validation survives a restart. If rows are missing, rerun the v59 copy.
ALTER TABLE github_delivery VALIDATE CONSTRAINT document_present;
ALTER TABLE github_commit_current VALIDATE CONSTRAINT document_present, VALIDATE CONSTRAINT check_name_copied;
ALTER TABLE github_commit_event VALIDATE CONSTRAINT document_present;
ALTER TABLE github_commit_subscription_snapshot VALIDATE CONSTRAINT document_present;
ALTER TABLE github_pr_state_current VALIDATE CONSTRAINT document_present;
ALTER TABLE github_pr_state_event VALIDATE CONSTRAINT document_present;
ALTER TABLE github_pr_state_subscription_snapshot VALIDATE CONSTRAINT document_present;
ALTER TABLE github_mergeability_event VALIDATE CONSTRAINT document_present;
