package migrations

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

//go:embed recipes_batch.sql
var recipeBatch string

// Goose holds the sampler advisory lock throughout RunDB. Each batch commits
// independently so a startup deadline or lost pod costs at most one batch.
// Readers continue using the old relations until Goose records completion.
func migrateRecipes(ctx context.Context, db *sql.DB) error {
	for batch := 0; ; {
		done, err := recipeTransaction(ctx, db, advanceRecipes)
		if err != nil {
			return fmt.Errorf("advance provider recipes: %w", err)
		}
		if done {
			switched, err := recipeTransaction(ctx, db, cutoverRecipes)
			if err != nil {
				return fmt.Errorf("switch provider recipe writers: %w", err)
			}
			if switched {
				// VALIDATE takes a weaker lock compatible with ongoing writes.
				// It is safe to repeat if Goose did not yet record completion.
				_, err := db.ExecContext(ctx, validateRecipeReferences)
				return err
			}
		}
		batch++
		if batch%100 == 0 {
			slog.InfoContext(ctx, "Provider recipe migration progressing", "transactions", batch)
		}
	}
}

// Never sit in the DDL lock queue behind a serving writer. A hot conversation
// can also conflict with a batch's foreign-key checks. Retry only rolled-back
// transactions and let the startup context bound the entire operation.
func recipeTransaction(ctx context.Context, db *sql.DB, run func(context.Context, *sql.Tx) (bool, error)) (bool, error) {
	for {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return false, err
		}
		done := false
		if _, err = tx.ExecContext(ctx, "SET LOCAL lock_timeout = '250ms'"); err == nil {
			done, err = run(ctx, tx)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		var state interface{ SQLState() string }
		if !errors.As(err, &state) {
			return done, err
		}
		switch state.SQLState() {
		case "55P03", "40P01", "40001":
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		default:
			return false, err
		}
	}
}

func advanceRecipes(ctx context.Context, tx *sql.Tx) (bool, error) {
	var installed, tracking, complete bool
	err := tx.QueryRowContext(ctx, `SELECT to_regclass('sampler_model_step') IS NOT NULL,
  to_regclass('sampler_recipe_queue') IS NOT NULL,
  EXISTS (SELECT FROM pg_trigger WHERE tgrelid='sampler_model_request'::regclass AND tgname='sampler_attach_provider_recipe')`).Scan(&installed, &tracking, &complete)
	if err != nil {
		return false, err
	}
	if complete && installed && !tracking {
		// A crash between cutover and Goose writing the nontransactional version.
		return true, nil
	}
	if installed != tracking || complete {
		return false, errors.New("inconsistent provider recipe migration state")
	}
	if !installed {
		ddl, _, err := recipeDDL()
		if err != nil {
			return false, err
		}
		_, err = tx.ExecContext(ctx, ddl+captureRecipes)
		return false, err
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM sampler_recipe_queue) OR EXISTS(SELECT FROM sampler_recipe_scan)`).Scan(&pending); err != nil {
		return false, err
	}
	if pending {
		_, err = tx.ExecContext(ctx, recipeBatch)
		return false, err
	}
	return true, nil
}

// READ COMMITTED is essential: the final empty check must see writers that
// committed while we acquired the locks. Never backfill under these locks.
func cutoverRecipes(ctx context.Context, tx *sql.Tx) (bool, error) {
	var tracking bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass('sampler_recipe_queue') IS NOT NULL").Scan(&tracking); err != nil || !tracking {
		return !tracking, err
	}
	_, triggers, err := recipeDDL()
	if err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, "LOCK TABLE sampler_conversation, sampler_intent, sampler_model_request IN ACCESS EXCLUSIVE MODE"); err != nil {
		return false, err
	}
	var pending bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM sampler_recipe_queue)").Scan(&pending); err != nil || pending {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `
 ALTER TABLE sampler_model_step
     ADD FOREIGN KEY (step_id) REFERENCES sampler_intent(id) NOT VALID,
     ADD FOREIGN KEY (conversation_id) REFERENCES sampler_conversation(id) NOT VALID;
 ALTER TABLE sampler_provider_attempt
     ADD FOREIGN KEY (intent_id) REFERENCES sampler_intent(id) NOT VALID;
 DROP TRIGGER sampler_queue_intent ON sampler_intent;
 DROP TRIGGER sampler_queue_request ON sampler_model_request;
 DROP FUNCTION sampler_queue_recipe();
 DROP TABLE sampler_recipe_queue, sampler_recipe_scan;
 `+triggers)
	return err == nil, err
}

const validateRecipeReferences = `
ALTER TABLE sampler_model_step
    VALIDATE CONSTRAINT sampler_model_step_step_id_fkey,
    VALIDATE CONSTRAINT sampler_model_step_conversation_id_fkey;
ALTER TABLE sampler_provider_attempt VALIDATE CONSTRAINT sampler_provider_attempt_intent_id_fkey;`

// Retain the original definitions, but install the three references to hot
// writer rows at cutover. Checking those FKs during the copy takes KEY SHARE
// locks against the serving sampler's FOR UPDATE, even without a table lock.
func recipeDDL() (string, string, error) {
	data, err := migrationFiles.ReadFile("schema/" + recipesFile)
	if err != nil {
		return "", "", err
	}
	sqlText := string(data)
	start := strings.Index(sqlText, "CREATE TABLE sampler_model_step (")
	end := strings.Index(sqlText, "INSERT INTO sampler_model_step (")
	triggers := strings.Index(sqlText, "CREATE FUNCTION sampler_project_provider_attempt()")
	if start < 0 || end <= start || triggers <= end {
		return "", "", errors.New("unexpected 0057 SQL layout")
	}
	ddl := sqlText[start:end]
	for _, reference := range []string{" REFERENCES sampler_intent(id)", " REFERENCES sampler_conversation(id)"} {
		ddl = strings.ReplaceAll(ddl, reference, "")
	}
	return ddl, sqlText[triggers:], nil
}

const captureRecipes = `
CREATE TABLE sampler_recipe_scan (after_step uuid);
INSERT INTO sampler_recipe_scan VALUES (NULL);
CREATE TABLE sampler_recipe_queue (seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, step_id uuid NOT NULL);
CREATE FUNCTION sampler_queue_recipe() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'sampler_intent' THEN
        INSERT INTO sampler_recipe_queue(step_id) VALUES (NEW.provider_step_id);
    ELSE
        INSERT INTO sampler_recipe_queue(step_id)
        SELECT provider_step_id FROM sampler_intent WHERE id=NEW.id AND provider_step_id IS NOT NULL;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER sampler_queue_intent AFTER INSERT OR UPDATE ON sampler_intent
    FOR EACH ROW WHEN (NEW.provider_step_id IS NOT NULL) EXECUTE FUNCTION sampler_queue_recipe();
CREATE TRIGGER sampler_queue_request AFTER INSERT ON sampler_model_request
    FOR EACH ROW EXECUTE FUNCTION sampler_queue_recipe();
`
