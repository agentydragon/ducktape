-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    -- Staging has the delivery indexes but not the branch observation tables yet.
    IF (SELECT max(version_id) FROM notification_service_goose_version) = 35 AND
       (SELECT is_applied FROM notification_service_goose_version WHERE version_id = 35 ORDER BY id DESC LIMIT 1) THEN
        IF to_regclass('github_repository') IS NULL OR to_regclass('subscription') IS NULL OR
           (SELECT count(*) FROM pg_index WHERE indisvalid AND indisready AND indexrelid IN (
               to_regclass('ix_github_delivery_match_fanout'), to_regclass('ix_github_delivery_match_event_fanout')
           )) <> 2 THEN
            RAISE EXCEPTION 'Incomplete Notifications v35 schema; finish migration with the previous image';
        END IF;
        RETURN;
    END IF;

    IF EXISTS (SELECT 1 FROM notification_service_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('notification_service_goose_version', 'notification_service_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'notifications baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;

CREATE TABLE github_commit_current (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    head_sha character varying NOT NULL,
    event character varying NOT NULL,
    entity_key character varying NOT NULL,
    last_sequence bigint NOT NULL,
    payload jsonb NOT NULL,
    CONSTRAINT github_commit_current_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[])))
);

CREATE TABLE github_commit_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    head_sha character varying NOT NULL,
    event character varying NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT github_commit_event_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[])))
);

ALTER TABLE github_commit_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME github_commit_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE github_commit_refresh (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    subject_kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    event character varying NOT NULL,
    generation bigint NOT NULL,
    last_success_at timestamptz,
    error_kind character varying,
    error character varying,
    error_since timestamptz,
    error_observed_at timestamptz,
    next_attempt timestamptz,
    claim uuid,
    claim_until timestamptz,
    CONSTRAINT github_commit_refresh_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_commit_refresh_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_commit_refresh_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[]))),
    CONSTRAINT github_commit_refresh_subject_kind_check CHECK (((subject_kind)::text = 'pull_request'::text))
);

CREATE TABLE github_commit_subscription_snapshot (
    subscription_id uuid NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    event character varying NOT NULL,
    sequence bigint NOT NULL,
    payload jsonb NOT NULL,
    CONSTRAINT github_commit_subscription_snapshot_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[])))
);

CREATE TABLE github_delivery (
    "position" bigint NOT NULL,
    app_id bigint NOT NULL,
    delivery_id uuid NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint,
    event character varying NOT NULL,
    action character varying,
    head_sha character varying,
    digest bytea NOT NULL,
    payload jsonb,
    received_at timestamptz DEFAULT CURRENT_TIMESTAMP NOT NULL,
    commit_normalized boolean DEFAULT false NOT NULL,
    pr_normalized boolean DEFAULT false NOT NULL,
    pr_normalized_action character varying,
    fact jsonb NOT NULL,
    CONSTRAINT github_delivery_payload_or_fact_required CHECK (((payload IS NOT NULL) OR (fact IS NOT NULL)))
);

ALTER TABLE github_delivery ALTER COLUMN "position" ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME github_delivery_position_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE github_delivery_subject (
    delivery_position bigint NOT NULL,
    repository_id bigint NOT NULL,
    kind character varying NOT NULL,
    subject_key character varying NOT NULL
);

CREATE TABLE github_installation (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    generation bigint NOT NULL
);

CREATE TABLE github_mergeability_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz DEFAULT clock_timestamp() NOT NULL
);

ALTER TABLE github_mergeability_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME github_mergeability_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE github_pr_state_current (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    event character varying NOT NULL,
    entity_id bigint NOT NULL,
    last_sequence bigint NOT NULL,
    payload jsonb NOT NULL,
    CONSTRAINT github_pr_state_current_event_check CHECK (((event)::text = ANY ((ARRAY['pull_request'::character varying, 'pull_request_review'::character varying])::text[])))
);

CREATE TABLE github_pr_state_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    event character varying NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT github_pr_state_event_event_check CHECK (((event)::text = ANY ((ARRAY['pull_request'::character varying, 'pull_request_review'::character varying])::text[])))
);

ALTER TABLE github_pr_state_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME github_pr_state_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE github_pr_state_subscription_snapshot (
    subscription_id uuid NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    event character varying NOT NULL,
    sequence bigint NOT NULL,
    payload jsonb NOT NULL,
    CONSTRAINT github_pr_state_subscription_snapshot_event_check CHECK (((event)::text = ANY ((ARRAY['pull_request'::character varying, 'pull_request_review'::character varying])::text[])))
);

CREATE TABLE github_pull_request (
    repository_id bigint NOT NULL,
    number bigint NOT NULL,
    base_ref character varying NOT NULL,
    head_sha character varying NOT NULL,
    base_sha character varying NOT NULL,
    state character varying NOT NULL,
    mergeability character varying NOT NULL,
    last_settled_mergeability character varying NOT NULL,
    snapshot_version bigint DEFAULT 1 NOT NULL,
    observed_at timestamptz NOT NULL,
    merge_commit_sha character varying,
    mergeability_recheck_attempt integer DEFAULT 0 NOT NULL,
    CONSTRAINT github_pull_request_last_settled_mergeability_check CHECK (((last_settled_mergeability)::text = ANY ((ARRAY['MERGEABLE'::character varying, 'CONFLICTING'::character varying, 'UNKNOWN'::character varying])::text[]))),
    CONSTRAINT github_pull_request_mergeability_check CHECK (((mergeability)::text = ANY ((ARRAY['MERGEABLE'::character varying, 'CONFLICTING'::character varying, 'UNKNOWN'::character varying])::text[]))),
    CONSTRAINT github_pull_request_mergeability_recheck_attempt_check CHECK ((mergeability_recheck_attempt >= 0)),
    CONSTRAINT github_pull_request_number_check CHECK ((number > 0)),
    CONSTRAINT github_pull_request_state_check CHECK (((state)::text = ANY ((ARRAY['OPEN'::character varying, 'CLOSED'::character varying, 'MERGED'::character varying])::text[])))
);

CREATE TABLE github_repository (
    repository_id bigint NOT NULL,
    full_name character varying NOT NULL
);

CREATE TABLE github_repository_access (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    generation bigint NOT NULL,
    validated_installation_generation bigint,
    checked_at timestamptz,
    valid_until timestamptz,
    last_success_at timestamptz,
    error_kind character varying,
    error character varying,
    error_since timestamptz,
    error_observed_at timestamptz,
    next_attempt timestamptz,
    claim uuid,
    claim_until timestamptz,
    CONSTRAINT github_access_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_access_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL))))
);

CREATE SEQUENCE github_repository_repository_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE github_repository_repository_id_seq OWNED BY github_repository.repository_id;

CREATE TABLE github_review_refresh (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    subject_kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    generation bigint NOT NULL,
    last_success_at timestamptz,
    error_kind character varying,
    error character varying,
    error_since timestamptz,
    error_observed_at timestamptz,
    next_attempt timestamptz,
    claim uuid,
    claim_until timestamptz,
    CONSTRAINT github_review_refresh_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_review_refresh_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_review_refresh_subject_kind_check CHECK (((subject_kind)::text = 'pull_request'::text))
);

CREATE TABLE github_subject (
    repository_id bigint NOT NULL,
    kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    generation bigint NOT NULL,
    last_success_at timestamptz,
    error_kind character varying,
    error character varying,
    error_since timestamptz,
    error_observed_at timestamptz,
    next_attempt timestamptz,
    claim uuid,
    claim_until timestamptz,
    CONSTRAINT github_subject_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_subject_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_subject_kind CHECK (((kind)::text = ANY ((ARRAY['pull_request'::character varying, 'issue'::character varying, 'branch'::character varying, 'commit'::character varying])::text[])))
);

CREATE TABLE github_subject_revision (
    repository_id bigint NOT NULL,
    kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    head_repository_id bigint NOT NULL,
    sha character varying NOT NULL
);

CREATE TABLE github_subscription_delivery (
    subscription_id uuid NOT NULL,
    delivery_position bigint NOT NULL
);

CREATE TABLE github_subscription_observation (
    subscription_id uuid NOT NULL,
    event character varying NOT NULL,
    sequence bigint NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

CREATE TABLE subscription (
    id uuid NOT NULL,
    idempotency_key character varying NOT NULL,
    version integer NOT NULL,
    actions_after_sequence bigint,
    cancelled boolean NOT NULL,
    expires_at timestamptz NOT NULL,
    next_attempt timestamptz,
    error character varying,
    generation bigint NOT NULL,
    github_start_position bigint,
    last_success_at timestamptz,
    error_kind character varying,
    error_since timestamptz,
    error_observed_at timestamptz,
    github_app_id bigint,
    github_installation_id bigint,
    github_repository_id bigint,
    github_subject_kind character varying,
    github_subject_key character varying,
    github_mergeability_after_sequence bigint DEFAULT 0 NOT NULL,
    github_mergeability_initialized boolean DEFAULT false NOT NULL,
    github_commit_after_sequence bigint DEFAULT 0 NOT NULL,
    github_pr_state_after_sequence bigint DEFAULT 0 NOT NULL,
    creation_proto bytea NOT NULL,
    source_provider character varying NOT NULL,
    session_id character varying NOT NULL,
    owner_identity_name character varying NOT NULL,
    owner_identity_uid character varying NOT NULL,
    claim uuid,
    claim_until timestamptz,
    CONSTRAINT subscription_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT subscription_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT subscription_owner_identity_present CHECK ((((owner_identity_name)::text <> ''::text) AND ((owner_identity_uid)::text <> ''::text))),
    CONSTRAINT subscription_source_provider CHECK (((source_provider IS NULL) OR ((source_provider)::text = ANY ((ARRAY['actions'::character varying, 'github'::character varying])::text[])))),
    CONSTRAINT subscription_typed_source_state CHECK (((source_provider IS NULL) OR
CASE source_provider
    WHEN 'actions'::text THEN ((actions_after_sequence IS NOT NULL) AND (github_start_position IS NULL) AND (github_app_id IS NULL) AND (github_installation_id IS NULL) AND (github_repository_id IS NULL) AND (github_subject_kind IS NULL) AND (github_subject_key IS NULL))
    WHEN 'github'::text THEN ((actions_after_sequence IS NULL) AND (github_start_position IS NOT NULL) AND (github_app_id IS NOT NULL) AND (github_installation_id IS NOT NULL) AND (github_repository_id IS NOT NULL) AND (github_subject_kind IS NOT NULL) AND (github_subject_key IS NOT NULL))
    ELSE false
END))
);

ALTER TABLE ONLY github_repository ALTER COLUMN repository_id SET DEFAULT nextval('github_repository_repository_id_seq'::regclass);

ALTER TABLE ONLY github_commit_current
    ADD CONSTRAINT github_commit_current_pkey PRIMARY KEY (app_id, installation_id, repository_id, head_sha, event, entity_key);

ALTER TABLE ONLY github_commit_event
    ADD CONSTRAINT github_commit_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY github_commit_refresh
    ADD CONSTRAINT github_commit_refresh_pkey PRIMARY KEY (app_id, installation_id, repository_id, subject_kind, subject_key, event);

ALTER TABLE ONLY github_commit_subscription_snapshot
    ADD CONSTRAINT github_commit_subscription_snapshot_pkey PRIMARY KEY (subscription_id, sequence);

ALTER TABLE ONLY github_delivery
    ADD CONSTRAINT github_delivery_app_id_delivery_id_key UNIQUE (app_id, delivery_id);

ALTER TABLE ONLY github_delivery
    ADD CONSTRAINT github_delivery_pkey PRIMARY KEY ("position");

ALTER TABLE ONLY github_delivery
    ADD CONSTRAINT github_delivery_position_repository UNIQUE ("position", repository_id);

ALTER TABLE ONLY github_delivery_subject
    ADD CONSTRAINT github_delivery_subject_pkey PRIMARY KEY (delivery_position, repository_id, kind, subject_key);

ALTER TABLE ONLY github_installation
    ADD CONSTRAINT github_installation_pkey PRIMARY KEY (app_id, installation_id);

ALTER TABLE ONLY github_mergeability_event
    ADD CONSTRAINT github_mergeability_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY github_pr_state_current
    ADD CONSTRAINT github_pr_state_current_pkey PRIMARY KEY (app_id, installation_id, repository_id, pull_request_number, event, entity_id);

ALTER TABLE ONLY github_pr_state_event
    ADD CONSTRAINT github_pr_state_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY github_pr_state_subscription_snapshot
    ADD CONSTRAINT github_pr_state_subscription_snapshot_pkey PRIMARY KEY (subscription_id, sequence);

ALTER TABLE ONLY github_pull_request
    ADD CONSTRAINT github_pull_request_pkey PRIMARY KEY (repository_id, number);

ALTER TABLE ONLY github_repository_access
    ADD CONSTRAINT github_repository_access_pkey PRIMARY KEY (app_id, installation_id, repository_id);

ALTER TABLE ONLY github_repository
    ADD CONSTRAINT github_repository_pkey PRIMARY KEY (repository_id);

ALTER TABLE ONLY github_review_refresh
    ADD CONSTRAINT github_review_refresh_pkey PRIMARY KEY (app_id, installation_id, repository_id, subject_kind, subject_key);

ALTER TABLE ONLY github_subject
    ADD CONSTRAINT github_subject_pkey PRIMARY KEY (repository_id, kind, subject_key);

ALTER TABLE ONLY github_subject_revision
    ADD CONSTRAINT github_subject_revision_pkey PRIMARY KEY (repository_id, kind, subject_key, head_repository_id, sha);

ALTER TABLE ONLY github_subscription_delivery
    ADD CONSTRAINT github_subscription_delivery_pkey PRIMARY KEY (subscription_id, delivery_position);

ALTER TABLE ONLY github_subscription_observation
    ADD CONSTRAINT github_subscription_observation_pkey PRIMARY KEY (subscription_id, event, sequence);

ALTER TABLE ONLY subscription
    ADD CONSTRAINT subscription_pkey PRIMARY KEY (id);

ALTER TABLE ONLY subscription
    ADD CONSTRAINT subscription_session_id_idempotency_key_key UNIQUE (session_id, idempotency_key);

CREATE INDEX ix_github_commit_current_revision ON github_commit_current (app_id, repository_id, head_sha, event);

CREATE INDEX ix_github_commit_event_created_at ON github_commit_event (created_at, sequence);

CREATE INDEX ix_github_commit_event_revision ON github_commit_event (app_id, repository_id, head_sha, event, sequence);

CREATE INDEX ix_github_commit_subscription_snapshot_page ON github_commit_subscription_snapshot (subscription_id, sequence);

CREATE INDEX ix_github_delivery_head ON github_delivery (app_id, repository_id, head_sha);

CREATE INDEX ix_github_delivery_match_event_fanout ON github_delivery (app_id, repository_id, installation_id, event, "position") WHERE (fact <> 'null'::jsonb);

CREATE INDEX ix_github_delivery_match_fanout ON github_delivery (app_id, repository_id, installation_id, "position") WHERE (fact <> 'null'::jsonb);

CREATE INDEX ix_github_delivery_received_at ON github_delivery (received_at, "position");

CREATE INDEX ix_github_delivery_repository_id ON github_delivery (repository_id);

CREATE INDEX ix_github_delivery_subject_lookup ON github_delivery_subject (repository_id, kind, subject_key, delivery_position);

CREATE INDEX ix_github_mergeability_event_created_at ON github_mergeability_event (created_at, sequence);

CREATE INDEX ix_github_mergeability_event_subject ON github_mergeability_event (app_id, repository_id, pull_request_number, sequence);

CREATE INDEX ix_github_pr_state_current_subject ON github_pr_state_current (app_id, repository_id, pull_request_number, event);

CREATE INDEX ix_github_pr_state_event_created_at ON github_pr_state_event (created_at, sequence);

CREATE INDEX ix_github_pr_state_event_subject ON github_pr_state_event (app_id, repository_id, pull_request_number, event, sequence);

CREATE INDEX ix_github_pr_state_subscription_snapshot_page ON github_pr_state_subscription_snapshot (subscription_id, sequence);

CREATE INDEX ix_github_pull_request_base ON github_pull_request (repository_id, base_ref);

CREATE INDEX subscription_session_owner_idx ON subscription (owner_identity_name, owner_identity_uid, session_id);

CREATE FUNCTION notify_subscription_session_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('agentplane_notification_subscription', CASE WHEN TG_OP = 'DELETE' THEN OLD.session_id ELSE NEW.session_id END);
    RETURN NULL;
END $$;

CREATE FUNCTION notify_github_subscription_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed_repository bigint;
    changed_kind text;
    changed_subject text;
    changed_app bigint;
    changed_installation bigint;
    affected_session text;
BEGIN
    IF TG_TABLE_NAME = 'github_installation' THEN
        changed_app := CASE WHEN TG_OP = 'DELETE' THEN OLD.app_id ELSE NEW.app_id END;
        changed_installation := CASE WHEN TG_OP = 'DELETE' THEN OLD.installation_id ELSE NEW.installation_id END;
        FOR affected_session IN
            SELECT DISTINCT s.session_id FROM subscription s
            WHERE s.github_app_id = changed_app AND (s.github_installation_id = changed_installation OR EXISTS (
                SELECT 1 FROM github_subject_revision r JOIN github_repository_access a
                    ON a.repository_id = r.head_repository_id AND a.app_id = changed_app
                       AND a.installation_id = changed_installation
                WHERE r.repository_id = s.github_repository_id AND r.kind = s.github_subject_kind
                  AND r.subject_key = s.github_subject_key))
        LOOP
            PERFORM pg_notify('agentplane_notification_subscription', affected_session);
        END LOOP;
    ELSIF TG_TABLE_NAME = 'github_repository_access' THEN
        changed_repository := CASE WHEN TG_OP = 'DELETE' THEN OLD.repository_id ELSE NEW.repository_id END;
        changed_app := CASE WHEN TG_OP = 'DELETE' THEN OLD.app_id ELSE NEW.app_id END;
        FOR affected_session IN
            SELECT DISTINCT s.session_id FROM subscription s
            WHERE s.github_app_id = changed_app AND
                (s.github_repository_id = changed_repository OR EXISTS (
                    SELECT 1 FROM github_subject_revision r
                    WHERE r.repository_id = s.github_repository_id AND r.kind = s.github_subject_kind
                      AND r.subject_key = s.github_subject_key AND r.head_repository_id = changed_repository))
        LOOP
            PERFORM pg_notify('agentplane_notification_subscription', affected_session);
        END LOOP;
    ELSE
        changed_repository := CASE WHEN TG_OP = 'DELETE' THEN OLD.repository_id ELSE NEW.repository_id END;
        IF TG_TABLE_NAME IN ('github_subject', 'github_subject_revision') THEN
            changed_kind := CASE WHEN TG_OP = 'DELETE' THEN OLD.kind ELSE NEW.kind END;
            changed_subject := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_key ELSE NEW.subject_key END;
        ELSE
            changed_kind := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_kind ELSE NEW.subject_kind END;
            changed_subject := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_key ELSE NEW.subject_key END;
        END IF;
        FOR affected_session IN
            SELECT DISTINCT s.session_id FROM subscription s
            WHERE s.github_repository_id = changed_repository AND s.github_subject_kind = changed_kind
              AND s.github_subject_key = changed_subject
        LOOP
            PERFORM pg_notify('agentplane_notification_subscription', affected_session);
        END LOOP;
    END IF;
    RETURN NULL;
END $$;

CREATE TRIGGER github_access_watch_change AFTER INSERT OR DELETE OR UPDATE ON github_repository_access FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

CREATE TRIGGER github_commit_refresh_watch_change AFTER INSERT OR DELETE OR UPDATE ON github_commit_refresh FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

CREATE TRIGGER github_installation_watch_change AFTER INSERT OR DELETE OR UPDATE ON github_installation FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

CREATE TRIGGER github_review_refresh_watch_change AFTER INSERT OR DELETE OR UPDATE ON github_review_refresh FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

CREATE TRIGGER github_subject_revision_watch_change AFTER INSERT OR DELETE OR UPDATE ON github_subject_revision FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

CREATE TRIGGER github_subject_watch_change AFTER INSERT OR DELETE OR UPDATE ON github_subject FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

CREATE TRIGGER subscription_watch_change AFTER INSERT OR DELETE OR UPDATE ON subscription FOR EACH ROW EXECUTE FUNCTION notify_subscription_session_change();

ALTER TABLE ONLY github_commit_current
    ADD CONSTRAINT github_commit_current_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_commit_event
    ADD CONSTRAINT github_commit_event_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_commit_refresh
    ADD CONSTRAINT github_commit_refresh_app_id_installation_id_repository_id_fkey FOREIGN KEY (app_id, installation_id, repository_id) REFERENCES github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY github_commit_refresh
    ADD CONSTRAINT github_commit_refresh_repository_id_subject_kind_subject_k_fkey FOREIGN KEY (repository_id, subject_kind, subject_key) REFERENCES github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY github_commit_subscription_snapshot
    ADD CONSTRAINT github_commit_subscription_snapshot_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY github_delivery_subject
    ADD CONSTRAINT github_delivery_subject_delivery_position_repository_id_fkey FOREIGN KEY (delivery_position, repository_id) REFERENCES github_delivery("position", repository_id) ON DELETE CASCADE;

ALTER TABLE ONLY github_delivery_subject
    ADD CONSTRAINT github_delivery_subject_repository_id_kind_subject_key_fkey FOREIGN KEY (repository_id, kind, subject_key) REFERENCES github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY github_mergeability_event
    ADD CONSTRAINT github_mergeability_event_repository_id_pull_request_numbe_fkey FOREIGN KEY (repository_id, pull_request_number) REFERENCES github_pull_request(repository_id, number);

ALTER TABLE ONLY github_pr_state_current
    ADD CONSTRAINT github_pr_state_current_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_pr_state_event
    ADD CONSTRAINT github_pr_state_event_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_pr_state_subscription_snapshot
    ADD CONSTRAINT github_pr_state_subscription_snapshot_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY github_pull_request
    ADD CONSTRAINT github_pull_request_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_repository_access
    ADD CONSTRAINT github_repository_access_app_id_installation_id_fkey FOREIGN KEY (app_id, installation_id) REFERENCES github_installation(app_id, installation_id);

ALTER TABLE ONLY github_repository_access
    ADD CONSTRAINT github_repository_access_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_review_refresh
    ADD CONSTRAINT github_review_refresh_app_id_installation_id_repository_id_fkey FOREIGN KEY (app_id, installation_id, repository_id) REFERENCES github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY github_review_refresh
    ADD CONSTRAINT github_review_refresh_repository_id_subject_kind_subject_k_fkey FOREIGN KEY (repository_id, subject_kind, subject_key) REFERENCES github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY github_subject
    ADD CONSTRAINT github_subject_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_subject_revision
    ADD CONSTRAINT github_subject_revision_head_repository_id_fkey FOREIGN KEY (head_repository_id) REFERENCES github_repository(repository_id);

ALTER TABLE ONLY github_subject_revision
    ADD CONSTRAINT github_subject_revision_repository_id_kind_subject_key_fkey FOREIGN KEY (repository_id, kind, subject_key) REFERENCES github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY github_subscription_delivery
    ADD CONSTRAINT github_subscription_delivery_delivery_position_fkey FOREIGN KEY (delivery_position) REFERENCES github_delivery("position") ON DELETE CASCADE;

ALTER TABLE ONLY github_subscription_delivery
    ADD CONSTRAINT github_subscription_delivery_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY github_subscription_observation
    ADD CONSTRAINT github_subscription_observation_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY subscription
    ADD CONSTRAINT subscription_github_access FOREIGN KEY (github_app_id, github_installation_id, github_repository_id) REFERENCES github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY subscription
    ADD CONSTRAINT subscription_github_subject FOREIGN KEY (github_repository_id, github_subject_kind, github_subject_key) REFERENCES github_subject(repository_id, kind, subject_key);
END
$baseline$;
-- +goose StatementEnd

-- A branch's current observation is separate from the retained set of revisions used for matching.
-- Its globally increasing version distinguishes a return to an earlier SHA from an unchanged head.
-- Keep the sequence across a down/up cycle: mailbox event keys can outlive these tables.
CREATE SEQUENCE IF NOT EXISTS github_branch_observation_version;
CREATE TABLE github_branch_observation (
    repository_id bigint NOT NULL REFERENCES github_repository (repository_id) ON DELETE CASCADE,
    app_id bigint NOT NULL,
    repository_name text NOT NULL,
    branch_name text NOT NULL,
    version bigint NOT NULL DEFAULT nextval('github_branch_observation_version'),
    head_sha text,
    previous_head_sha text,
    observed_at timestamptz NOT NULL,
    checked_at timestamptz NOT NULL,
    webhook_seen boolean,
    PRIMARY KEY (repository_id, branch_name),
    UNIQUE (version)
);

-- Checkpoints are advanced after the idempotent mailbox append, not before it.
CREATE TABLE github_branch_subscription_checkpoint (
    subscription_id uuid PRIMARY KEY REFERENCES subscription (id) ON DELETE CASCADE,
    version bigint NOT NULL
);
