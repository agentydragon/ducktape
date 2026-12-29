-- +goose Up
-- All serving Policy replicas must use canonical owner kinds directly.
DROP FUNCTION public.stored_claim_kind(text);
