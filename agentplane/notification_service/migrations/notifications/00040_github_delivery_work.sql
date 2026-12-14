-- +goose Up
-- A receipt is matchable only after its subject links and head SHA are published.
-- Protect unprocessed receipts from deletion even if an older cleaner runs.
CREATE TABLE github_delivery_work (
    delivery_position bigint PRIMARY KEY REFERENCES github_delivery ("position"),
    projection json NOT NULL
);

-- +goose Down
DROP TABLE github_delivery_work;
