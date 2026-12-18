-- +goose Up
-- Rollback floor: 0065 on every writer. No supported binary calls the route-less entry point.
-- 0067 fills older recipes, then validates this constraint without blocking writes.
SET LOCAL lock_timeout = '250ms';
DROP FUNCTION sampler_begin_provider_attempt(
    uuid, uuid, integer, text, json, uuid, smallint, smallint, double precision,
    uuid, varchar, text, text, text, text, text[], text[]
);
ALTER TABLE sampler_request_recipe ADD CONSTRAINT sampler_request_recipe_route_check
    CHECK (api IS NOT NULL AND connection IS NOT NULL AND provider_model IS NOT NULL AND url IS NOT NULL) NOT VALID;
