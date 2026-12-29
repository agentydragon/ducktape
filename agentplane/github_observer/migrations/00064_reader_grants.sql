-- +goose Up
-- CNPG creates this role in a deployment. The service login cannot, so a missing role fails startup
-- there until CNPG has created it. Test logins are superusers and create it here.
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'agentplane_reader') THEN
        CREATE ROLE agentplane_reader NOLOGIN;
    END IF;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
    NULL; -- Another test database's migration created the cluster-wide role first.
END $$;
-- +goose StatementEnd
GRANT SELECT ON
    github_branch_observation,
    github_branch_subscription_checkpoint,
    github_comment_event,
    github_comment_refresh,
    github_commit_current,
    github_commit_event,
    github_commit_refresh,
    github_commit_subscription_snapshot,
    github_delivery,
    github_delivery_subject,
    github_delivery_work,
    github_installation,
    github_mergeability_event,
    github_pr_api_budget,
    github_pr_state_current,
    github_pr_state_event,
    github_pr_state_subscription_snapshot,
    github_pull_request,
    github_repository,
    github_repository_access,
    github_review_refresh,
    github_subject,
    github_subject_revision,
    github_subscription_delivery,
    github_subscription_observation,
    notification_service_goose_version,
    subscription
TO agentplane_reader;

-- +goose Down
REVOKE SELECT ON
    github_branch_observation,
    github_branch_subscription_checkpoint,
    github_comment_event,
    github_comment_refresh,
    github_commit_current,
    github_commit_event,
    github_commit_refresh,
    github_commit_subscription_snapshot,
    github_delivery,
    github_delivery_subject,
    github_delivery_work,
    github_installation,
    github_mergeability_event,
    github_pr_api_budget,
    github_pr_state_current,
    github_pr_state_event,
    github_pr_state_subscription_snapshot,
    github_pull_request,
    github_repository,
    github_repository_access,
    github_review_refresh,
    github_subject,
    github_subject_revision,
    github_subscription_delivery,
    github_subscription_observation,
    notification_service_goose_version,
    subscription
FROM agentplane_reader;
