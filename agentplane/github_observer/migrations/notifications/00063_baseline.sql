-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM notification_service_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('notification_service_goose_version', 'notification_service_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'notification_service v63 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

SET LOCAL check_function_bodies = off;

-- +goose StatementBegin
CREATE FUNCTION public.github_legacy_projection(document json) RETURNS jsonb
    LANGUAGE sql IMMUTABLE STRICT
    AS $$
    SELECT CASE WHEN document::text LIKE '%\u%' ESCAPE '' THEN
        regexp_replace(document::text,
            '(?i)(\\\\|\\ud[89ab][0-9a-f]{2}\\ud[cdef][0-9a-f]{2})|\\u(0000|d[89a-f][0-9a-f]{2})',
            '\1', 'g')::jsonb
        ELSE document::jsonb END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.project_github_commit_current() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    doc jsonb := github_legacy_projection(NEW.payload_json);
BEGIN
    NEW.provider_id := NULLIF(doc->>'id', '')::bigint;
    NEW.observed_at := NULLIF(doc->>'observedAt', '')::timestamptz;
    IF NEW.event = 'check_run' THEN
        NEW.check_app_id := COALESCE(NULLIF(doc->>'appId', '')::bigint, NULLIF(doc->>'checkAppId', '')::bigint);
        NEW.check_status := doc->>'status';
        NEW.check_conclusion := doc->>'conclusion';
        NEW.commit_state := NULL;
    ELSE
        NEW.check_app_id := NULL;
        NEW.check_status := NULL;
        NEW.check_conclusion := NULL;
        NEW.commit_state := COALESCE(doc->>'state', doc->>'status');
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.project_github_commit_event() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.check_status := CASE WHEN NEW.event = 'check_run'
        THEN github_legacy_projection(NEW.payload_json)->>'status' END;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.project_github_pr_current() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    doc jsonb := github_legacy_projection(NEW.payload_json);
BEGIN
    NEW.action := doc->>'action';
    NEW.pr_state := CASE WHEN NEW.event = 'pull_request' THEN doc->>'state' END;
    NEW.head_sha := CASE WHEN NEW.event = 'pull_request' THEN doc->>'headSha' END;
    NEW.base_ref := CASE WHEN NEW.event = 'pull_request' THEN doc->>'baseRef' END;
    NEW.reviewer_id := CASE WHEN NEW.event = 'pull_request_review' THEN (doc#>>'{reviewer,id}')::bigint END;
    NEW.review_state := CASE WHEN NEW.event = 'pull_request_review' THEN doc->>'state' END;
    NEW.commit_sha := CASE WHEN NEW.event = 'pull_request_review' THEN doc->>'commitSha' END;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.project_github_pr_event() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.action := github_legacy_projection(NEW.payload_json)->>'action';
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE SEQUENCE public.github_branch_observation_version
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE public.github_branch_observation (
    repository_id bigint NOT NULL,
    app_id bigint NOT NULL,
    repository_name text NOT NULL,
    branch_name text NOT NULL,
    version bigint DEFAULT nextval('public.github_branch_observation_version'::regclass) NOT NULL,
    head_sha text,
    previous_head_sha text,
    observed_at timestamp with time zone NOT NULL,
    checked_at timestamp with time zone NOT NULL,
    webhook_seen boolean
);

CREATE TABLE public.github_branch_subscription_checkpoint (
    subscription_id uuid NOT NULL,
    version bigint NOT NULL
);

CREATE TABLE public.github_comment_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    event text NOT NULL,
    comment_id bigint NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    body_digest bytea NOT NULL,
    payload json,
    created_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    CONSTRAINT github_comment_event_comment_id_check CHECK ((comment_id > 0)),
    CONSTRAINT github_comment_event_event_check CHECK ((event = ANY (ARRAY['issue_comment'::text, 'pull_request_review_comment'::text]))),
    CONSTRAINT github_comment_event_pull_request_number_check CHECK ((pull_request_number > 0))
);

ALTER TABLE public.github_comment_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.github_comment_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.github_comment_refresh (
    app_id bigint CONSTRAINT github_review_refresh_app_id_not_null NOT NULL,
    installation_id bigint CONSTRAINT github_review_refresh_installation_id_not_null NOT NULL,
    repository_id bigint CONSTRAINT github_review_refresh_repository_id_not_null NOT NULL,
    subject_kind character varying CONSTRAINT github_review_refresh_subject_kind_not_null NOT NULL,
    subject_key character varying CONSTRAINT github_review_refresh_subject_key_not_null NOT NULL,
    generation bigint CONSTRAINT github_review_refresh_generation_not_null NOT NULL,
    last_success_at timestamp with time zone,
    error_kind character varying,
    error character varying,
    error_since timestamp with time zone,
    error_observed_at timestamp with time zone,
    next_attempt timestamp with time zone,
    claim uuid,
    claim_until timestamp with time zone,
    event text NOT NULL,
    api_wait_since timestamp with time zone,
    CONSTRAINT github_comment_refresh_event_check CHECK ((event = ANY (ARRAY['issue_comment'::text, 'pull_request_review_comment'::text]))),
    CONSTRAINT github_review_refresh_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_review_refresh_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_review_refresh_subject_kind_check CHECK (((subject_kind)::text = 'pull_request'::text))
);

CREATE TABLE public.github_commit_current (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    head_sha character varying NOT NULL,
    event character varying NOT NULL,
    entity_key character varying NOT NULL,
    last_sequence bigint NOT NULL,
    provider_id bigint,
    check_app_id bigint,
    check_status text,
    check_conclusion text,
    commit_state text,
    observed_at timestamp with time zone,
    poll_through_position bigint DEFAULT 0 NOT NULL,
    payload_json json NOT NULL,
    check_name_bytes bytea,
    CONSTRAINT github_commit_current_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[])))
);

CREATE TABLE public.github_commit_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    head_sha character varying NOT NULL,
    event character varying NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    check_status text,
    payload_json json NOT NULL,
    CONSTRAINT github_commit_event_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[])))
);

ALTER TABLE public.github_commit_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.github_commit_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.github_commit_refresh (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    subject_kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    event character varying NOT NULL,
    generation bigint NOT NULL,
    last_success_at timestamp with time zone,
    error_kind character varying,
    error character varying,
    error_since timestamp with time zone,
    error_observed_at timestamp with time zone,
    next_attempt timestamp with time zone,
    claim uuid,
    claim_until timestamp with time zone,
    api_wait_since timestamp with time zone,
    CONSTRAINT github_commit_refresh_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_commit_refresh_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_commit_refresh_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[]))),
    CONSTRAINT github_commit_refresh_subject_kind_check CHECK (((subject_kind)::text = 'pull_request'::text))
);

CREATE TABLE public.github_commit_subscription_snapshot (
    subscription_id uuid NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    event character varying NOT NULL,
    sequence bigint NOT NULL,
    payload_json json NOT NULL,
    CONSTRAINT github_commit_subscription_snapshot_event_check CHECK (((event)::text = ANY ((ARRAY['check_run'::character varying, 'status'::character varying])::text[])))
);

CREATE TABLE public.github_delivery (
    "position" bigint NOT NULL,
    app_id bigint NOT NULL,
    delivery_id uuid NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint,
    event character varying NOT NULL,
    action character varying,
    head_sha character varying,
    digest bytea NOT NULL,
    received_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    commit_normalized boolean DEFAULT false NOT NULL,
    pr_normalized boolean DEFAULT false NOT NULL,
    pr_normalized_action character varying,
    comment_covered_through timestamp with time zone,
    raw_body bytea,
    fact_json json NOT NULL
);

ALTER TABLE public.github_delivery ALTER COLUMN "position" ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.github_delivery_position_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.github_delivery_subject (
    delivery_position bigint NOT NULL,
    repository_id bigint NOT NULL,
    kind character varying NOT NULL,
    subject_key character varying NOT NULL
);

CREATE TABLE public.github_delivery_work (
    delivery_position bigint NOT NULL,
    projection json NOT NULL
);

CREATE TABLE public.github_installation (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    generation bigint NOT NULL
);

CREATE TABLE public.github_mergeability_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    payload_json json NOT NULL
);

ALTER TABLE public.github_mergeability_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.github_mergeability_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.github_pr_api_budget (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    request_clock timestamp with time zone,
    blocked_until timestamp with time zone
);

CREATE TABLE public.github_pr_state_current (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    event character varying NOT NULL,
    entity_id bigint NOT NULL,
    last_sequence bigint NOT NULL,
    pr_state text,
    action text,
    head_sha text,
    base_ref text,
    reviewer_id bigint,
    review_state text,
    commit_sha text,
    poll_through_position bigint DEFAULT 0 NOT NULL,
    payload_json json NOT NULL,
    CONSTRAINT github_pr_state_current_event_check CHECK (((event)::text = ANY ((ARRAY['pull_request'::character varying, 'pull_request_review'::character varying])::text[]))),
    CONSTRAINT github_pr_state_current_projection_check CHECK (((((event)::text = 'pull_request'::text) AND (pr_state IS NOT NULL) AND (pr_state = ANY (ARRAY['OPEN'::text, 'CLOSED'::text, 'MERGED'::text])) AND (head_sha IS NOT NULL) AND (base_ref IS NOT NULL) AND (reviewer_id IS NULL) AND (review_state IS NULL) AND (commit_sha IS NULL)) OR (((event)::text = 'pull_request_review'::text) AND (pr_state IS NULL) AND (head_sha IS NULL) AND (base_ref IS NULL) AND (reviewer_id IS NOT NULL) AND (reviewer_id > 0) AND (review_state IS NOT NULL) AND (review_state = ANY (ARRAY['APPROVED'::text, 'CHANGES_REQUESTED'::text, 'COMMENTED'::text, 'DISMISSED'::text])) AND (commit_sha IS NOT NULL) AND (commit_sha ~ '^[0-9a-f]{40}$'::text))))
);

CREATE TABLE public.github_pr_state_event (
    sequence bigint NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint NOT NULL,
    event character varying NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    action text,
    payload_json json NOT NULL,
    CONSTRAINT github_pr_state_event_event_check CHECK (((event)::text = ANY ((ARRAY['pull_request'::character varying, 'pull_request_review'::character varying])::text[])))
);

ALTER TABLE public.github_pr_state_event ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.github_pr_state_event_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE public.github_pr_state_subscription_snapshot (
    subscription_id uuid NOT NULL,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    pull_request_number bigint CONSTRAINT github_pr_state_subscription_snaps_pull_request_number_not_null NOT NULL,
    event character varying NOT NULL,
    sequence bigint NOT NULL,
    payload_json json NOT NULL,
    CONSTRAINT github_pr_state_subscription_snapshot_event_check CHECK (((event)::text = ANY ((ARRAY['pull_request'::character varying, 'pull_request_review'::character varying])::text[])))
);

CREATE TABLE public.github_pull_request (
    repository_id bigint NOT NULL,
    number bigint NOT NULL,
    base_ref character varying NOT NULL,
    head_sha character varying NOT NULL,
    base_sha character varying NOT NULL,
    state character varying NOT NULL,
    mergeability character varying NOT NULL,
    last_settled_mergeability character varying NOT NULL,
    snapshot_version bigint DEFAULT 1 NOT NULL,
    observed_at timestamp with time zone NOT NULL,
    merge_commit_sha character varying,
    mergeability_recheck_attempt integer DEFAULT 0 NOT NULL,
    mergeability_head_rechecks integer DEFAULT 0 NOT NULL,
    CONSTRAINT github_pull_request_last_settled_mergeability_check CHECK (((last_settled_mergeability)::text = ANY ((ARRAY['MERGEABLE'::character varying, 'CONFLICTING'::character varying, 'UNKNOWN'::character varying])::text[]))),
    CONSTRAINT github_pull_request_mergeability_check CHECK (((mergeability)::text = ANY ((ARRAY['MERGEABLE'::character varying, 'CONFLICTING'::character varying, 'UNKNOWN'::character varying])::text[]))),
    CONSTRAINT github_pull_request_mergeability_head_rechecks_check CHECK ((mergeability_head_rechecks >= 0)),
    CONSTRAINT github_pull_request_mergeability_recheck_attempt_check CHECK ((mergeability_recheck_attempt >= 0)),
    CONSTRAINT github_pull_request_number_check CHECK ((number > 0)),
    CONSTRAINT github_pull_request_state_check CHECK (((state)::text = ANY ((ARRAY['OPEN'::character varying, 'CLOSED'::character varying, 'MERGED'::character varying])::text[])))
);

CREATE TABLE public.github_repository (
    repository_id bigint NOT NULL,
    full_name character varying NOT NULL
);

CREATE TABLE public.github_repository_access (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    generation bigint NOT NULL,
    validated_installation_generation bigint,
    checked_at timestamp with time zone,
    valid_until timestamp with time zone,
    last_success_at timestamp with time zone,
    error_kind character varying,
    error character varying,
    error_since timestamp with time zone,
    error_observed_at timestamp with time zone,
    next_attempt timestamp with time zone,
    claim uuid,
    claim_until timestamp with time zone,
    api_wait_since timestamp with time zone,
    app_api_wait_since timestamp with time zone,
    CONSTRAINT github_access_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_access_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL))))
);

CREATE SEQUENCE public.github_repository_repository_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.github_repository_repository_id_seq OWNED BY public.github_repository.repository_id;

CREATE TABLE public.github_review_refresh (
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    subject_kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    generation bigint NOT NULL,
    last_success_at timestamp with time zone,
    error_kind character varying,
    error character varying,
    error_since timestamp with time zone,
    error_observed_at timestamp with time zone,
    next_attempt timestamp with time zone,
    claim uuid,
    claim_until timestamp with time zone,
    api_wait_since timestamp with time zone,
    CONSTRAINT github_review_refresh_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_review_refresh_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_review_refresh_subject_kind_check CHECK (((subject_kind)::text = 'pull_request'::text))
);

CREATE TABLE public.github_subject (
    repository_id bigint NOT NULL,
    kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    generation bigint NOT NULL,
    last_success_at timestamp with time zone,
    error_kind character varying,
    error character varying,
    error_since timestamp with time zone,
    error_observed_at timestamp with time zone,
    next_attempt timestamp with time zone,
    claim uuid,
    claim_until timestamp with time zone,
    api_wait_since timestamp with time zone,
    CONSTRAINT github_subject_error_kind CHECK (((error_kind)::text = ANY ((ARRAY['rate_limited'::character varying, 'unavailable'::character varying, 'access_denied'::character varying, 'source_changed'::character varying, 'processing_error'::character varying])::text[]))),
    CONSTRAINT github_subject_error_state CHECK ((((error IS NULL) AND (error_kind IS NULL) AND (error_since IS NULL) AND (error_observed_at IS NULL)) OR ((error IS NOT NULL) AND (error_kind IS NOT NULL) AND (error_since IS NOT NULL) AND (error_observed_at IS NOT NULL)))),
    CONSTRAINT github_subject_kind CHECK (((kind)::text = ANY ((ARRAY['pull_request'::character varying, 'issue'::character varying, 'branch'::character varying, 'commit'::character varying])::text[])))
);

CREATE TABLE public.github_subject_revision (
    repository_id bigint NOT NULL,
    kind character varying NOT NULL,
    subject_key character varying NOT NULL,
    sha character varying NOT NULL
);

CREATE TABLE public.github_subscription_delivery (
    subscription_id uuid NOT NULL,
    delivery_position bigint NOT NULL
);

CREATE TABLE public.github_subscription_observation (
    subscription_id uuid NOT NULL,
    event character varying NOT NULL,
    sequence bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.subscription (
    id uuid NOT NULL,
    actions_after_sequence bigint,
    expires_at timestamp with time zone NOT NULL,
    next_attempt timestamp with time zone,
    error character varying,
    generation bigint NOT NULL,
    github_start_position bigint,
    last_success_at timestamp with time zone,
    error_kind character varying,
    error_since timestamp with time zone,
    error_observed_at timestamp with time zone,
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
    owner_identity_name character varying NOT NULL,
    owner_identity_uid character varying NOT NULL,
    claim uuid,
    claim_until timestamp with time zone,
    github_shadow_candidate boolean,
    github_ci_events text[],
    github_comments_since timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    due_reason text,
    due_reason_at timestamp with time zone,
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

ALTER TABLE ONLY public.github_repository ALTER COLUMN repository_id SET DEFAULT nextval('public.github_repository_repository_id_seq'::regclass);

ALTER TABLE ONLY public.github_branch_observation
    ADD CONSTRAINT github_branch_observation_pkey PRIMARY KEY (repository_id, branch_name);

ALTER TABLE ONLY public.github_branch_observation
    ADD CONSTRAINT github_branch_observation_version_key UNIQUE (version);

ALTER TABLE ONLY public.github_branch_subscription_checkpoint
    ADD CONSTRAINT github_branch_subscription_checkpoint_pkey PRIMARY KEY (subscription_id);

ALTER TABLE ONLY public.github_comment_event
    ADD CONSTRAINT github_comment_event_app_id_installation_id_repository_id_p_key UNIQUE (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest);

ALTER TABLE ONLY public.github_comment_event
    ADD CONSTRAINT github_comment_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY public.github_comment_refresh
    ADD CONSTRAINT github_comment_refresh_pkey PRIMARY KEY (app_id, installation_id, repository_id, subject_kind, subject_key, event);

ALTER TABLE ONLY public.github_commit_current
    ADD CONSTRAINT github_commit_current_pkey PRIMARY KEY (app_id, installation_id, repository_id, head_sha, event, entity_key);

ALTER TABLE ONLY public.github_commit_event
    ADD CONSTRAINT github_commit_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY public.github_commit_refresh
    ADD CONSTRAINT github_commit_refresh_pkey PRIMARY KEY (app_id, installation_id, repository_id, subject_kind, subject_key, event);

ALTER TABLE ONLY public.github_commit_subscription_snapshot
    ADD CONSTRAINT github_commit_subscription_snapshot_pkey PRIMARY KEY (subscription_id, sequence);

ALTER TABLE ONLY public.github_delivery
    ADD CONSTRAINT github_delivery_app_id_delivery_id_key UNIQUE (app_id, delivery_id);

ALTER TABLE ONLY public.github_delivery
    ADD CONSTRAINT github_delivery_pkey PRIMARY KEY ("position");

ALTER TABLE ONLY public.github_delivery
    ADD CONSTRAINT github_delivery_position_repository UNIQUE ("position", repository_id);

ALTER TABLE ONLY public.github_delivery_subject
    ADD CONSTRAINT github_delivery_subject_pkey PRIMARY KEY (delivery_position, repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_delivery_work
    ADD CONSTRAINT github_delivery_work_pkey PRIMARY KEY (delivery_position);

ALTER TABLE ONLY public.github_installation
    ADD CONSTRAINT github_installation_pkey PRIMARY KEY (app_id, installation_id);

ALTER TABLE ONLY public.github_mergeability_event
    ADD CONSTRAINT github_mergeability_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY public.github_pr_api_budget
    ADD CONSTRAINT github_pr_api_budget_pkey PRIMARY KEY (app_id, installation_id);

ALTER TABLE ONLY public.github_pr_state_current
    ADD CONSTRAINT github_pr_state_current_pkey PRIMARY KEY (app_id, installation_id, repository_id, pull_request_number, event, entity_id);

ALTER TABLE ONLY public.github_pr_state_event
    ADD CONSTRAINT github_pr_state_event_pkey PRIMARY KEY (sequence);

ALTER TABLE ONLY public.github_pr_state_subscription_snapshot
    ADD CONSTRAINT github_pr_state_subscription_snapshot_pkey PRIMARY KEY (subscription_id, sequence);

ALTER TABLE ONLY public.github_pull_request
    ADD CONSTRAINT github_pull_request_pkey PRIMARY KEY (repository_id, number);

ALTER TABLE ONLY public.github_repository_access
    ADD CONSTRAINT github_repository_access_pkey PRIMARY KEY (app_id, installation_id, repository_id);

ALTER TABLE ONLY public.github_repository
    ADD CONSTRAINT github_repository_pkey PRIMARY KEY (repository_id);

ALTER TABLE ONLY public.github_review_refresh
    ADD CONSTRAINT github_review_refresh_pkey PRIMARY KEY (app_id, installation_id, repository_id, subject_kind, subject_key);

ALTER TABLE ONLY public.github_subject
    ADD CONSTRAINT github_subject_pkey PRIMARY KEY (repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_subject_revision
    ADD CONSTRAINT github_subject_revision_pkey PRIMARY KEY (repository_id, kind, subject_key, sha);

ALTER TABLE ONLY public.github_subscription_delivery
    ADD CONSTRAINT github_subscription_delivery_pkey PRIMARY KEY (subscription_id, delivery_position);

ALTER TABLE ONLY public.github_subscription_observation
    ADD CONSTRAINT github_subscription_observation_pkey PRIMARY KEY (subscription_id, event, sequence);

ALTER TABLE ONLY public.subscription
    ADD CONSTRAINT subscription_pkey PRIMARY KEY (id);

CREATE INDEX ix_delivery_json_event ON public.github_delivery USING btree (app_id, repository_id, installation_id, event, "position") WHERE (json_typeof(fact_json) <> 'null'::text);

CREATE INDEX ix_delivery_json_match ON public.github_delivery USING btree (app_id, repository_id, installation_id, "position") WHERE (json_typeof(fact_json) <> 'null'::text);

CREATE INDEX ix_delivery_raw_expiry ON public.github_delivery USING btree (received_at, "position") WHERE (raw_body IS NOT NULL);

CREATE INDEX ix_github_comment_event_created_at ON public.github_comment_event USING btree (created_at, sequence);

CREATE INDEX ix_github_comment_event_subject ON public.github_comment_event USING btree (app_id, installation_id, repository_id, pull_request_number, sequence) WHERE (payload IS NOT NULL);

CREATE INDEX ix_github_commit_current_revision ON public.github_commit_current USING btree (app_id, repository_id, head_sha, event);

CREATE INDEX ix_github_commit_event_created_at ON public.github_commit_event USING btree (created_at, sequence);

CREATE INDEX ix_github_commit_event_revision ON public.github_commit_event USING btree (app_id, repository_id, head_sha, event, sequence);

CREATE INDEX ix_github_commit_subscription_snapshot_page ON public.github_commit_subscription_snapshot USING btree (subscription_id, sequence);

CREATE INDEX ix_github_delivery_head ON public.github_delivery USING btree (app_id, repository_id, head_sha);

CREATE INDEX ix_github_delivery_received_at ON public.github_delivery USING btree (received_at, "position");

CREATE INDEX ix_github_delivery_repository_id ON public.github_delivery USING btree (repository_id);

CREATE INDEX ix_github_delivery_subject_lookup ON public.github_delivery_subject USING btree (repository_id, kind, subject_key, delivery_position);

CREATE INDEX ix_github_mergeability_event_created_at ON public.github_mergeability_event USING btree (created_at, sequence);

CREATE INDEX ix_github_mergeability_event_subject ON public.github_mergeability_event USING btree (app_id, repository_id, pull_request_number, sequence);

CREATE INDEX ix_github_pr_state_current_subject ON public.github_pr_state_current USING btree (app_id, repository_id, pull_request_number, event);

CREATE INDEX ix_github_pr_state_event_created_at ON public.github_pr_state_event USING btree (created_at, sequence);

CREATE INDEX ix_github_pr_state_event_subject ON public.github_pr_state_event USING btree (app_id, repository_id, pull_request_number, event, sequence);

CREATE INDEX ix_github_pr_state_subscription_snapshot_page ON public.github_pr_state_subscription_snapshot USING btree (subscription_id, sequence);

CREATE INDEX ix_github_pull_request_base ON public.github_pull_request USING btree (repository_id, base_ref);

CREATE INDEX ix_subscription_github_comment_subject ON public.subscription USING btree (github_repository_id, github_subject_kind, github_subject_key, github_app_id, github_installation_id, github_comments_since);

CREATE TRIGGER github_commit_current_project_payload BEFORE INSERT OR UPDATE OF event, payload_json ON public.github_commit_current FOR EACH ROW EXECUTE FUNCTION public.project_github_commit_current();

CREATE TRIGGER github_commit_event_project_payload BEFORE INSERT OR UPDATE OF event, payload_json ON public.github_commit_event FOR EACH ROW EXECUTE FUNCTION public.project_github_commit_event();

CREATE TRIGGER github_pr_current_project_payload BEFORE INSERT OR UPDATE OF event, payload_json ON public.github_pr_state_current FOR EACH ROW EXECUTE FUNCTION public.project_github_pr_current();

CREATE TRIGGER github_pr_event_project_payload BEFORE INSERT OR UPDATE OF payload_json ON public.github_pr_state_event FOR EACH ROW EXECUTE FUNCTION public.project_github_pr_event();

ALTER TABLE ONLY public.github_branch_observation
    ADD CONSTRAINT github_branch_observation_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.github_branch_subscription_checkpoint
    ADD CONSTRAINT github_branch_subscription_checkpoint_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.github_comment_event
    ADD CONSTRAINT github_comment_event_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_comment_refresh
    ADD CONSTRAINT github_comment_refresh_app_id_installation_id_repository_i_fkey FOREIGN KEY (app_id, installation_id, repository_id) REFERENCES public.github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY public.github_comment_refresh
    ADD CONSTRAINT github_comment_refresh_repository_id_subject_kind_subject__fkey FOREIGN KEY (repository_id, subject_kind, subject_key) REFERENCES public.github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_commit_current
    ADD CONSTRAINT github_commit_current_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_commit_event
    ADD CONSTRAINT github_commit_event_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_commit_refresh
    ADD CONSTRAINT github_commit_refresh_app_id_installation_id_repository_id_fkey FOREIGN KEY (app_id, installation_id, repository_id) REFERENCES public.github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY public.github_commit_refresh
    ADD CONSTRAINT github_commit_refresh_repository_id_subject_kind_subject_k_fkey FOREIGN KEY (repository_id, subject_kind, subject_key) REFERENCES public.github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_commit_subscription_snapshot
    ADD CONSTRAINT github_commit_subscription_snapshot_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.github_delivery_subject
    ADD CONSTRAINT github_delivery_subject_delivery_position_repository_id_fkey FOREIGN KEY (delivery_position, repository_id) REFERENCES public.github_delivery("position", repository_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.github_delivery_subject
    ADD CONSTRAINT github_delivery_subject_repository_id_kind_subject_key_fkey FOREIGN KEY (repository_id, kind, subject_key) REFERENCES public.github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_delivery_work
    ADD CONSTRAINT github_delivery_work_delivery_position_fkey FOREIGN KEY (delivery_position) REFERENCES public.github_delivery("position");

ALTER TABLE ONLY public.github_mergeability_event
    ADD CONSTRAINT github_mergeability_event_repository_id_pull_request_numbe_fkey FOREIGN KEY (repository_id, pull_request_number) REFERENCES public.github_pull_request(repository_id, number);

ALTER TABLE ONLY public.github_pr_state_current
    ADD CONSTRAINT github_pr_state_current_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_pr_state_event
    ADD CONSTRAINT github_pr_state_event_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_pr_state_subscription_snapshot
    ADD CONSTRAINT github_pr_state_subscription_snapshot_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.github_pull_request
    ADD CONSTRAINT github_pull_request_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_repository_access
    ADD CONSTRAINT github_repository_access_app_id_installation_id_fkey FOREIGN KEY (app_id, installation_id) REFERENCES public.github_installation(app_id, installation_id);

ALTER TABLE ONLY public.github_repository_access
    ADD CONSTRAINT github_repository_access_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_review_refresh
    ADD CONSTRAINT github_review_refresh_app_id_installation_id_repository_id_fkey FOREIGN KEY (app_id, installation_id, repository_id) REFERENCES public.github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY public.github_review_refresh
    ADD CONSTRAINT github_review_refresh_repository_id_subject_kind_subject_k_fkey FOREIGN KEY (repository_id, subject_kind, subject_key) REFERENCES public.github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_subject
    ADD CONSTRAINT github_subject_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES public.github_repository(repository_id);

ALTER TABLE ONLY public.github_subject_revision
    ADD CONSTRAINT github_subject_revision_repository_id_kind_subject_key_fkey FOREIGN KEY (repository_id, kind, subject_key) REFERENCES public.github_subject(repository_id, kind, subject_key);

ALTER TABLE ONLY public.github_subscription_delivery
    ADD CONSTRAINT github_subscription_delivery_delivery_position_fkey FOREIGN KEY (delivery_position) REFERENCES public.github_delivery("position") ON DELETE CASCADE;

ALTER TABLE ONLY public.github_subscription_delivery
    ADD CONSTRAINT github_subscription_delivery_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.github_subscription_observation
    ADD CONSTRAINT github_subscription_observation_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES public.subscription(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.subscription
    ADD CONSTRAINT subscription_github_access FOREIGN KEY (github_app_id, github_installation_id, github_repository_id) REFERENCES public.github_repository_access(app_id, installation_id, repository_id);

ALTER TABLE ONLY public.subscription
    ADD CONSTRAINT subscription_github_subject FOREIGN KEY (github_repository_id, github_subject_kind, github_subject_key) REFERENCES public.github_subject(repository_id, kind, subject_key);
