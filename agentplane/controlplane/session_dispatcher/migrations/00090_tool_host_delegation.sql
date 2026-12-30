-- +goose Up
-- Only the two tool hosts can delegate an Identity without an Action receipt.
ALTER TABLE session_record
    DROP CONSTRAINT ck_session_service_proof,
    ADD CONSTRAINT ck_session_service_proof CHECK (
        (service_spiffe_id IS NULL OR (service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$' AND creator_identity_uid IS NULL))
        AND (num_nonnulls(delegated_identity_uid, action_request_id, action_execution_id) = 0
            OR (service_spiffe_id IS NOT NULL AND delegated_identity_uid IS NOT NULL
                AND (num_nonnulls(action_request_id, action_execution_id) = 2
                    OR (service_spiffe_id IN ('spiffe://agentplane/central-sampler', 'spiffe://agentplane/mcp-edge')
                        AND num_nonnulls(action_request_id, action_execution_id) = 0)))));
ALTER TABLE dispatch_record
    DROP CONSTRAINT ck_dispatch_service_proof,
    ADD CONSTRAINT ck_dispatch_service_proof CHECK (
        (service_spiffe_id IS NULL OR (service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$' AND actor_identity_uid IS NULL))
        AND (num_nonnulls(delegated_identity_uid, action_request_id, action_execution_id) = 0
            OR (service_spiffe_id IS NOT NULL AND delegated_identity_uid IS NOT NULL
                AND (num_nonnulls(action_request_id, action_execution_id) = 2
                    OR (service_spiffe_id IN ('spiffe://agentplane/central-sampler', 'spiffe://agentplane/mcp-edge')
                        AND num_nonnulls(action_request_id, action_execution_id) = 0)))));
