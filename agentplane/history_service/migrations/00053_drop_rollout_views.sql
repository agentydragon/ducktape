-- +goose Up
-- Every History replica uses the relations migration 52 renamed.
DROP VIEW public.thread_checkpoint;
DROP VIEW public.thread_entity;
DROP VIEW public.thread_evidence;
DROP VIEW public.thread_history_summary;
DROP VIEW public.thread_native_link;
DROP VIEW public.thread_payload_chunk;
DROP VIEW public.thread_payload_manifest;
