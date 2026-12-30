-- +goose Up
-- Delete the closed Sessions recorded before creator attribution, so every Session and Dispatch row names its
-- creator or actor. Their Dispatches and delivery leases have no foreign key; mailboxes, placements, handoffs
-- and watching subscriptions cascade. History keeps their events.
CREATE TEMPORARY TABLE unattributed_session ON COMMIT DROP AS
    SELECT session_id FROM session_record WHERE creator_identity_uid IS NULL AND service_spiffe_id IS NULL;
DELETE FROM dispatch_record WHERE session_id IN (SELECT session_id FROM unattributed_session)
    OR (actor_identity_uid IS NULL AND service_spiffe_id IS NULL);
DELETE FROM session_delivery_lease WHERE session_id IN (SELECT session_id FROM unattributed_session);
DELETE FROM session_record WHERE session_id IN (SELECT session_id FROM unattributed_session);
