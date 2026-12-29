-- Columns used by this cross-database audit and its isolated fixture only.
-- Production schemas belong to Dispatcher, central sampler and History respectively.
CREATE TABLE session_record (session_id varchar PRIMARY KEY, environment_uid uuid NOT NULL, closed_at timestamptz, spec bytea NOT NULL, creation_spec bytea);
CREATE TABLE sampler_conversation (id uuid PRIMARY KEY, stopped boolean NOT NULL);
CREATE TABLE sampler_session (id varchar PRIMARY KEY, conversation_id uuid NOT NULL, configuration bytea NOT NULL);
CREATE TABLE session_history (id uuid PRIMARY KEY, environment_uid varchar, feed_state bytea);
-- History Goose 38 replaces the original JSON column with binary Attached.
CREATE TABLE session_history_summary (session_id uuid PRIMARY KEY, attached bytea);
