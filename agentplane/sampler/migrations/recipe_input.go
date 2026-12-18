package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

func retireRecipeInputs(ctx context.Context, db *sql.DB) error {
	if _, err := recipeTransaction(ctx, db, initRecipeInputRetirement); err != nil {
		return fmt.Errorf("initialize provider request input retirement: %w", err)
	}
	for batch := 1; ; batch++ {
		done, err := recipeTransaction(ctx, db, retireRecipeInputBatch)
		if err != nil {
			return fmt.Errorf("retire duplicate provider request input: %w", err)
		}
		if done {
			return nil
		}
		if batch%100 == 0 {
			slog.InfoContext(ctx, "Provider request input retirement progressing", "batches", batch)
		}
	}
}

func initRecipeInputRetirement(ctx context.Context, tx *sql.Tx) (bool, error) {
	// The 0060 sequence starts at or beyond the largest supplied legacy position.
	// Bound the scan while new conversations and requests continue to arrive.
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS sampler_recipe_input_retirement AS
		SELECT (SELECT conversation_id FROM sampler_provider_attempt WHERE request_position IS NOT NULL
				ORDER BY conversation_id LIMIT 1) AS conversation_id,
			(SELECT conversation_id FROM sampler_provider_attempt WHERE request_position IS NOT NULL
				ORDER BY conversation_id DESC LIMIT 1) AS through_conversation,
			(SELECT last_value FROM sampler_provider_request_position_seq) AS through_position,
			NULL::bigint AS before_position, NULL::uuid AS before_intent`)
	return false, err
}

func retireRecipeInputBatch(ctx context.Context, tx *sql.Tx) (bool, error) {
	// Keep LIMIT inside the per-conversation index lookup. Joining the progress
	// row before LIMIT can sort the entire attempt table on every page.
	_, err := tx.ExecContext(ctx, `
	CREATE TEMP TABLE sampler_recipe_input_batch ON COMMIT DROP AS
	SELECT a.intent_id, a.request_position, (i.request_json::text=r.request_json::text) AS retire
	FROM sampler_recipe_input_retirement p
	CROSS JOIN LATERAL (
		SELECT a.intent_id, a.request_position, a.step_id, a.recipe_id
		FROM sampler_provider_attempt a
		WHERE a.conversation_id=p.conversation_id AND a.request_position IS NOT NULL
			AND a.request_position<=COALESCE(p.before_position,p.through_position)
			AND (a.request_position IS DISTINCT FROM p.before_position OR a.intent_id<p.before_intent)
		ORDER BY a.request_position DESC,a.intent_id DESC LIMIT 128
	) a
	JOIN sampler_intent i ON i.id=a.intent_id
	JOIN sampler_request_recipe r USING (step_id,recipe_id);

	-- Keep the writer's conversation-then-intent lock order. The existing
	-- (conversation_id, request_position DESC) index enumerates a single conversation.
	SELECT c.id FROM sampler_conversation c
	WHERE c.id=(SELECT conversation_id FROM sampler_recipe_input_retirement)
		AND EXISTS (SELECT 1 FROM sampler_recipe_input_batch b WHERE b.retire)
	FOR NO KEY UPDATE OF c;

	UPDATE sampler_intent i SET request_json=NULL
	FROM sampler_recipe_input_batch b
	JOIN sampler_provider_attempt a ON a.intent_id=b.intent_id
	JOIN sampler_request_recipe r USING (step_id,recipe_id)
	WHERE b.retire AND i.id=b.intent_id AND i.request_json::text=r.request_json::text;

	UPDATE sampler_recipe_input_retirement
	SET (before_position,before_intent)=(
		SELECT request_position,intent_id FROM sampler_recipe_input_batch ORDER BY request_position,intent_id LIMIT 1
	)
	WHERE EXISTS (SELECT 1 FROM sampler_recipe_input_batch);`)
	if err != nil {
		return false, err
	}
	var havePage bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sampler_recipe_input_batch)`).Scan(&havePage); err != nil || havePage {
		return false, err
	}

	var haveConversation bool
	err = tx.QueryRowContext(ctx, `UPDATE sampler_recipe_input_retirement p SET conversation_id=(
		SELECT a.conversation_id FROM sampler_provider_attempt a
		WHERE a.conversation_id>p.conversation_id AND a.conversation_id<=p.through_conversation
			AND a.request_position IS NOT NULL AND a.request_position<=p.through_position
		ORDER BY a.conversation_id LIMIT 1
	), before_position=NULL, before_intent=NULL RETURNING conversation_id IS NOT NULL`).Scan(&haveConversation)
	if err != nil || haveConversation {
		return false, err
	}
	// If Goose has yet to record completion after this commit, a repeated scan
	// sees the null inputs and does not rewrite any intent again.
	_, err = tx.ExecContext(ctx, `DROP TABLE sampler_recipe_input_retirement`)
	return true, err
}
