-- Dispatcher-owned Session lifecycle. Existing Sessions remain runnable after upgrade.
ALTER TABLE session ADD COLUMN lifecycle_value integer NOT NULL DEFAULT 1;
ALTER TABLE session ADD CONSTRAINT session_lifecycle_state CHECK (lifecycle_value IN (1, 2, 3));
CREATE INDEX ix_session_lifecycle ON session (lifecycle_value);
