-- +goose Up
-- No Dispatcher image reads the retired Dispatch watch cursor floor.
DROP TABLE dispatch_watch_retention;
