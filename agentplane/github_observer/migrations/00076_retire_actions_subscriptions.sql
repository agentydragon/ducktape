-- +goose Up
LOCK TABLE subscription IN SHARE ROW EXCLUSIVE MODE;

-- +goose StatementBegin
DO $retire$
BEGIN
    IF EXISTS (SELECT 1 FROM subscription WHERE source_provider = 'actions' AND expires_at > now()) THEN
        RAISE EXCEPTION 'cannot retire unexpired Observer Actions subscriptions';
    END IF;
END
$retire$;
-- +goose StatementEnd

DELETE FROM subscription WHERE source_provider = 'actions' AND expires_at <= now();
