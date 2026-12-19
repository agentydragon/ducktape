-- +goose Up
-- Only the retired diagnostic copies live here. Journal cursors and request recipes stay intact.
DROP TABLE sampler_http_body;
