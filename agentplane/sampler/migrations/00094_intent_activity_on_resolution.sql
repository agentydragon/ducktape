-- +goose Up
-- Activity reads only whether an intent is resolved, so an update notifies only when that or its kind changes.
-- Replacing a settled result, as an interrupt or the conversion of JSON results to protos does, notifies nobody.
DROP TRIGGER sampler_activity_intent ON sampler_intent;
CREATE TRIGGER sampler_activity_intent AFTER INSERT OR DELETE ON sampler_intent
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();
CREATE TRIGGER sampler_activity_intent_resolution AFTER UPDATE OF result_json, result_proto, effect_kind ON sampler_intent
    FOR EACH ROW WHEN ((OLD.result_json IS NULL AND OLD.result_proto IS NULL) <> (NEW.result_json IS NULL AND NEW.result_proto IS NULL)
        OR OLD.effect_kind IS DISTINCT FROM NEW.effect_kind)
    EXECUTE FUNCTION notify_sampler_activity();
