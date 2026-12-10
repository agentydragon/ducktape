package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// EffectJSONInventory counts legacy payloads that have not been copied. A marker in
// place of missing raw data must be reconciled with journal evidence by an operator.
type EffectJSONInventory struct {
	MissingIntentControl int64
	IntentRequests       int64
	IntentResults        int64
	InterruptResults     int64
	MissingEvidence      int64
}

func (r EffectJSONInventory) Empty() bool { return r == (EffectJSONInventory{}) }

func (s *Store) InventoryEffectJSON(ctx context.Context) (EffectJSONInventory, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var r EffectJSONInventory
	err := s.db.QueryRowContext(ctx, `
		SELECT intents.control, intents.requests, intents.results, interrupts.results, intents.markers + interrupts.markers
		FROM (
			SELECT count(*) FILTER (WHERE effect_kind IS NULL) AS control,
				count(*) FILTER (WHERE request_json IS NULL) AS requests,
				count(*) FILTER (WHERE result_json IS NULL AND result IS NOT NULL) AS results,
				count(*) FILTER (WHERE request_json IS NULL AND request->'payload_in_json_column' = 'true'::jsonb) +
				count(*) FILTER (WHERE result_json IS NULL AND result->'payload_in_json_column' = 'true'::jsonb) AS markers
			FROM sampler_intent
		) intents CROSS JOIN (
			SELECT count(*) FILTER (WHERE result_json IS NULL AND result IS NOT NULL) AS results,
				count(*) FILTER (WHERE result_json IS NULL AND result->'payload_in_json_column' = 'true'::jsonb) AS markers
			FROM sampler_interrupt
		) interrupts`).Scan(&r.MissingIntentControl, &r.IntentRequests, &r.IntentResults, &r.InterruptResults, &r.MissingEvidence)
	return r, err
}

// Page through IDs before finding recoverable gaps, so a sparse backlog cannot
// cause a single batch to scan the rest of the table. Lock only recoverable
// rows, and advance past busy rows; the final inventory reports any leftovers.
// Existing raw bytes win even if the legacy column has newer retry control.
const backfillIntentJSON = `
	WITH page AS MATERIALIZED (
		SELECT id FROM sampler_intent
		WHERE ($1::uuid IS NULL OR id > $1)
		ORDER BY id LIMIT $2
	), ready AS MATERIALIZED (
		SELECT i.id FROM sampler_intent i JOIN page USING(id)
		WHERE i.effect_kind IS NULL
			OR (i.request_json IS NULL AND i.request->'payload_in_json_column' IS DISTINCT FROM 'true'::jsonb)
			OR (i.result_json IS NULL AND i.result IS NOT NULL AND i.result->'payload_in_json_column' IS DISTINCT FROM 'true'::jsonb)
		FOR UPDATE OF i SKIP LOCKED
	), updated AS (
		UPDATE sampler_intent i SET
			-- Fire the control mirror for pre-migration rows without replacing their legacy payload.
			request = i.request,
			request_json = CASE WHEN i.request_json IS NULL AND i.request->'payload_in_json_column' IS DISTINCT FROM 'true'::jsonb
				THEN i.request::json ELSE i.request_json END,
			result_json = CASE WHEN i.result_json IS NULL AND i.result->'payload_in_json_column' IS DISTINCT FROM 'true'::jsonb
				THEN i.result::json ELSE i.result_json END
		FROM ready WHERE i.id = ready.id
	)
	SELECT id FROM page ORDER BY id DESC LIMIT 1`

const backfillInterruptJSON = `
	WITH page AS MATERIALIZED (
		SELECT id FROM sampler_interrupt
		WHERE ($1::uuid IS NULL OR id > $1)
		ORDER BY id LIMIT $2
	), ready AS MATERIALIZED (
		SELECT i.id FROM sampler_interrupt i JOIN page USING(id)
		WHERE i.result_json IS NULL AND i.result IS NOT NULL
			AND i.result->'payload_in_json_column' IS DISTINCT FROM 'true'::jsonb
		FOR UPDATE OF i SKIP LOCKED
	), updated AS (
		UPDATE sampler_interrupt i SET result_json = i.result::json
		FROM ready WHERE i.id = ready.id
	)
	SELECT id FROM page ORDER BY id DESC LIMIT 1`

// BackfillEffectJSON copies one pass of missing payloads in bounded transactions.
// Locked rows and concurrent old-writer inserts can remain; check the returned
// inventory and repeat after every sampler is running a dual writer.
func (s *Store) BackfillEffectJSON(ctx context.Context, batchRows int) (EffectJSONInventory, error) {
	if batchRows < 1 || batchRows > 2000 {
		return EffectJSONInventory{}, errors.New("effect JSON batch rows must be between 1 and 2000")
	}
	for _, query := range []string{backfillIntentJSON, backfillInterruptJSON} {
		var after uuid.NullUUID
		for {
			next, err := s.backfillEffectJSONBatch(ctx, query, after, batchRows)
			if err != nil {
				return EffectJSONInventory{}, fmt.Errorf("backfill sampler effect JSON: %w", err)
			}
			if !next.Valid {
				break
			}
			after = next
		}
	}
	return s.InventoryEffectJSON(ctx)
}

func (s *Store) backfillEffectJSONBatch(ctx context.Context, query string, after uuid.NullUUID, rows int) (uuid.NullUUID, error) {
	ctx, cancel := context.WithTimeout(ctx, min(s.operationTimeout, 5*time.Second))
	defer cancel()
	var next uuid.NullUUID
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "sampler.backfill_effect_json", func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, query, after, rows).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return next, err
}

// CheckEffectReadiness refuses to start a reader that would mistake a missing
// raw result for an unresolved effect. Pre-cutover writers must already mirror
// both the payload and its control metadata.
func (s *Store) CheckEffectReadiness(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var gaps bool
	if err := s.db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM sampler_intent WHERE effect_kind IS NULL OR request_json IS NULL
			OR (result IS NULL) <> (result_json IS NULL))
		OR EXISTS(SELECT 1 FROM sampler_interrupt WHERE (result IS NULL) <> (result_json IS NULL))`).Scan(&gaps); err != nil {
		return err
	}
	if gaps {
		return errors.New("sampler effect backfill is incomplete; run backfill-effect-json --apply and verify zero gaps")
	}
	return nil
}
