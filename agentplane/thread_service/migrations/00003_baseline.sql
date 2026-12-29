-- +goose Up
-- Keep the deployed version number so Goose leaves completed databases and their history untouched.
-- +goose StatementBegin
DO $baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM thread_service_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('thread_service_goose_version', 'thread_service_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'thread_service v3 baseline found unrecognized objects or migration history; finish migration with the previous image';
    END IF;
END
$baseline$;
-- +goose StatementEnd

CREATE TABLE public.delivery_cursor (
    subscription_id uuid NOT NULL,
    thread_id uuid NOT NULL,
    after_change bigint NOT NULL,
    lifecycle_version bigint DEFAULT 0 NOT NULL,
    CONSTRAINT delivery_cursor_check CHECK (((after_change >= 0) AND ((after_change > 0) OR (lifecycle_version > 0))))
);

CREATE TABLE public.revision (
    thread_id uuid NOT NULL,
    change_no bigint NOT NULL,
    message_id uuid NOT NULL,
    "position" bigint NOT NULL,
    revision bigint NOT NULL,
    by_agent boolean NOT NULL,
    request_key text NOT NULL,
    body text NOT NULL,
    recorded_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL
);

CREATE TABLE public.thread (
    thread_id uuid NOT NULL,
    agent_name text,
    agent_uid text,
    revoked boolean DEFAULT false NOT NULL,
    last_change bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    closed_at timestamptz,
    lifecycle_version bigint DEFAULT 0 NOT NULL,
    CONSTRAINT thread_check CHECK (((agent_name IS NULL) = (agent_uid IS NULL)))
);

CREATE TABLE public.thread_transition (
    thread_id uuid NOT NULL,
    lifecycle_version bigint NOT NULL,
    after_change bigint NOT NULL,
    closed boolean NOT NULL
);

ALTER TABLE ONLY public.delivery_cursor
    ADD CONSTRAINT delivery_cursor_pkey PRIMARY KEY (subscription_id);

ALTER TABLE ONLY public.revision
    ADD CONSTRAINT revision_pkey PRIMARY KEY (thread_id, change_no);

ALTER TABLE ONLY public.revision
    ADD CONSTRAINT revision_thread_id_by_agent_request_key_key UNIQUE (thread_id, by_agent, request_key);

ALTER TABLE ONLY public.revision
    ADD CONSTRAINT revision_thread_id_message_id_revision_key UNIQUE (thread_id, message_id, revision);

ALTER TABLE ONLY public.thread
    ADD CONSTRAINT thread_pkey PRIMARY KEY (thread_id);

ALTER TABLE ONLY public.thread_transition
    ADD CONSTRAINT thread_transition_pkey PRIMARY KEY (thread_id, lifecycle_version);

CREATE INDEX revision_latest ON public.revision USING btree (thread_id, "position" DESC, revision DESC);

CREATE INDEX thread_member ON public.thread USING btree (agent_uid, thread_id) WHERE (NOT revoked);

ALTER TABLE ONLY public.delivery_cursor
    ADD CONSTRAINT delivery_cursor_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES public.thread(thread_id);

ALTER TABLE ONLY public.revision
    ADD CONSTRAINT revision_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES public.thread(thread_id);

ALTER TABLE ONLY public.thread_transition
    ADD CONSTRAINT thread_transition_thread_id_fkey FOREIGN KEY (thread_id) REFERENCES public.thread(thread_id);
