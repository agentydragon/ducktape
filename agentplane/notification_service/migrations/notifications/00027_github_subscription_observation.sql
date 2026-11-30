-- +goose Up
-- A GitHub subscription's commit and pull-request-state observations are appended to the Session mailbox, so
-- what it has been given is recorded here instead of in the inbox entries it matched. An observation can start to
-- match after later ones were given (a head is associated with the subject late), so this is a set, not a
-- position. `event` is part of the key because commit and pull-request-state events number their sequences
-- separately. `created_at` lets cleanup drop a row once the observation it names is past retention. Sessions are
-- stopped for the cutover, so no existing subscription is backfilled.
CREATE TABLE github_subscription_observation (
    subscription_id uuid NOT NULL REFERENCES subscription (id) ON DELETE CASCADE,
    event varchar NOT NULL,
    sequence bigint NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (subscription_id, event, sequence)
);
