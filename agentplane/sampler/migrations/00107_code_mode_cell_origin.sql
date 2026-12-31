-- +goose Up

-- No persistent pool cells have been scheduled yet. Require the originating
-- model intent before the first writer can create a cell.
ALTER TABLE code_mode_cell
    ADD COLUMN origin_intent_id uuid NOT NULL REFERENCES sampler_intent(id);
