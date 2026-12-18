package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/lib/pq"
)

// recipeRouteCursor is the last committed (step_id, recipe_id). Recipes are immutable and
// 0066 rejects new route-less ones, so one ascending pass visits each remaining recipe once.
type recipeRouteCursor struct{ step, recipe string }

func fillRecipeRoutes(ctx context.Context, db *sql.DB) error {
	cursor := recipeRouteCursor{step: "00000000-0000-0000-0000-000000000000", recipe: "00000000-0000-0000-0000-000000000000"}
	for batch := 1; ; batch++ {
		var next recipeRouteCursor
		done, err := recipeTransaction(ctx, db, func(ctx context.Context, tx *sql.Tx) (bool, error) {
			var err error
			next, err = fillRecipeRouteBatch(ctx, tx, cursor)
			return next == cursor, err
		})
		if err != nil {
			return fmt.Errorf("fill provider recipe routes after %+v: %w", cursor, err)
		}
		if done {
			break
		}
		cursor = next
		if batch%100 == 0 {
			slog.InfoContext(ctx, "Provider recipe route backfill progressing", "batches", batch)
		}
	}
	// VALIDATE takes a lock that admits writes. With the check valid, SET NOT NULL skips its scan.
	// A restart after the final commit but before Goose records it finds the check gone.
	if _, err := recipeTransaction(ctx, db, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_constraint
			WHERE conrelid='sampler_request_recipe'::regclass AND conname='sampler_request_recipe_route_check')`).Scan(&pending); err != nil || !pending {
			return true, err
		}
		_, err := tx.ExecContext(ctx, `ALTER TABLE sampler_request_recipe VALIDATE CONSTRAINT sampler_request_recipe_route_check`)
		return true, err
	}); err != nil {
		return fmt.Errorf("validate provider recipe routes: %w", err)
	}
	if _, err := recipeTransaction(ctx, db, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		// One ALTER would drop the check before setting NOT NULL, forcing the scan.
		if _, err := tx.ExecContext(ctx, `ALTER TABLE sampler_request_recipe
			ALTER COLUMN api SET NOT NULL, ALTER COLUMN connection SET NOT NULL,
			ALTER COLUMN provider_model SET NOT NULL, ALTER COLUMN url SET NOT NULL`); err != nil {
			return false, err
		}
		_, err := tx.ExecContext(ctx, `ALTER TABLE sampler_request_recipe DROP CONSTRAINT IF EXISTS sampler_request_recipe_route_check`)
		return true, err
	}); err != nil {
		return fmt.Errorf("require provider recipe routes: %w", err)
	}
	return nil
}

// fillRecipeRouteBatch decodes routes in Go: PostgreSQL JSON field extraction de-escapes every
// string and fails on an escaped NUL or lone surrogate elsewhere in the request.
func fillRecipeRouteBatch(ctx context.Context, tx *sql.Tx, cursor recipeRouteCursor) (recipeRouteCursor, error) {
	rows, err := tx.QueryContext(ctx, `SELECT step_id,recipe_id,request_json FROM sampler_request_recipe
		WHERE (step_id,recipe_id)>($1::uuid,$2::uuid) AND api IS NULL ORDER BY step_id,recipe_id LIMIT 512`, cursor.step, cursor.recipe)
	if err != nil {
		return cursor, err
	}
	defer rows.Close()
	var steps, recipes, apis, connections, models, urls []string
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&cursor.step, &cursor.recipe, &raw); err != nil {
			return cursor, err
		}
		// The stored sessionstore.ProviderRequest field names.
		var route struct {
			API           string `json:"api"`
			Connection    string `json:"connection"`
			ProviderModel string `json:"provider_model"`
			URL           string `json:"url"`
		}
		if err := json.Unmarshal(raw, &route); err != nil {
			return cursor, fmt.Errorf("recipe %s/%s: %w", cursor.step, cursor.recipe, err)
		}
		steps, recipes = append(steps, cursor.step), append(recipes, cursor.recipe)
		apis, connections = append(apis, route.API), append(connections, route.Connection)
		models, urls = append(models, route.ProviderModel), append(urls, route.URL)
	}
	if err := rows.Err(); err != nil || len(steps) == 0 {
		return cursor, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sampler_request_recipe r
		SET api=v.api, connection=v.connection, provider_model=v.provider_model, url=v.url
		FROM unnest($1::uuid[],$2::uuid[],$3::text[],$4::text[],$5::text[],$6::text[])
			AS v(step_id,recipe_id,api,connection,provider_model,url)
		WHERE (r.step_id,r.recipe_id)=(v.step_id,v.recipe_id)`,
		pq.Array(steps), pq.Array(recipes), pq.Array(apis), pq.Array(connections), pq.Array(models), pq.Array(urls))
	return cursor, err
}
