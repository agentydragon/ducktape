-- +goose Up
-- A GitHub subscription's webhook deliveries are appended to the Session mailbox, not to the inbox, so what a
-- subscription has been given is recorded here instead of in the inbox entries it matched. A delivery can start
-- to match after later ones were given (a commit is associated with the subject late), so this is a set, not a
-- position. Sessions are stopped for the cutover, so no existing subscription is backfilled.
CREATE TABLE github_subscription_delivery (
    subscription_id uuid NOT NULL REFERENCES subscription (id) ON DELETE CASCADE,
    delivery_position bigint NOT NULL REFERENCES github_delivery ("position") ON DELETE CASCADE,
    PRIMARY KEY (subscription_id, delivery_position)
);
