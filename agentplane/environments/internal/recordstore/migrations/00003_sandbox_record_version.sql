-- +goose Up
-- Resource versions of the store's own writes. A write takes the next value, or the row's version plus one when a
-- mirrored copy of the API server's version is ahead of it, so a row's versions only grow.
CREATE SEQUENCE sandbox_record_version AS bigint;
