package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// recipeKey is a sampler_request_recipe primary key.
type recipeKey struct {
	StepID   uuid.UUID `json:"step_id"`
	RecipeID uuid.UUID `json:"recipe_id"`
}

// legacyRecipe is a recipe's request_json, written before recipes stored protos. kind and method were always the
// step's kind and POST.
type legacyRecipe struct {
	Kind                  string                   `json:"kind"`
	Method                string                   `json:"method"`
	API                   string                   `json:"api"`
	Connection            string                   `json:"connection"`
	ProviderModel         string                   `json:"provider_model"`
	URL                   string                   `json:"url"`
	Headers               map[string]string        `json:"headers"`
	ExtraHeaders          map[string]string        `json:"extra_headers"`
	ContextID             string                   `json:"context_id"`
	ProfileID             string                   `json:"profile_id"`
	SourceContextID       string                   `json:"source_context_id"`
	SourceNativeContextID string                   `json:"source_native_context_id"`
	SourceControl         *legacySourceControl     `json:"source_control"`
	ProjectionKey         string                   `json:"projection_key"`
	PrefixIDs             []string                 `json:"prefix_ids"`
	SuffixIDs             []string                 `json:"suffix_ids"`
	CompactionControl     *legacyCompactionControl `json:"compaction_control"`
}

type legacySourceControl struct {
	PendingEffort     *string                  `json:"pending_effort"`
	ExecutionSnapshot *legacyExecutionSnapshot `json:"execution_snapshot"`
}

type legacyExecutionSnapshot struct {
	Cells []struct {
		CellID string `json:"cell_id"`
		Status string `json:"status"`
	} `json:"cells"`
	Processes []struct {
		SessionID int64  `json:"session_id"`
		Status    string `json:"status"`
		TTY       bool   `json:"tty"`
		ExitCode  *int32 `json:"exit_code"`
	} `json:"processes"`
}

// legacyCompactionControl is a compaction recipe's compaction_control. chat_user_messages_only was true in every
// Chat Completions recipe that had it.
type legacyCompactionControl struct {
	KeepRecentTurns      int32  `json:"keep_recent_turns"`
	KeepRecentTokens     int32  `json:"keep_recent_tokens"`
	ChatUserMessagesOnly bool   `json:"chat_user_messages_only"`
	PerMessageEffort     bool   `json:"per_message_effort"`
	ReplacementRole      string `json:"replacement_role"`
	ReplacementTemplate  string `json:"replacement_template"`
}

// recipeColumns are the typed columns that a JSON recipe repeats.
type recipeColumns struct {
	api, connection, providerModel, url, profileID, projectionKey string
	contextID, sourceContextID                                    sql.NullString
	prefixIDs, suffixIDs                                          pq.StringArray
}

// convertedRecipe is a recipe's request_proto and retry columns.
type convertedRecipe struct {
	key                recipeKey
	request            []byte
	retryContextID     sql.NullString
	retryPendingEffort sql.NullString
}

// recipeProtos converts the JSON recipes among page keys per batch. Each becomes the request_proto and retry columns
// that the Sampler's reader derives from it. A recipe whose JSON disagrees with its typed columns fails the batch:
// the reader would render a different request from it.
func recipeProtos(page int) background.Batch[recipeKey] {
	return func(ctx context.Context, tx *sql.Tx, after *recipeKey) (background.Step[recipeKey], error) {
		var step background.Step[recipeKey]
		query := "SELECT step_id, recipe_id, request_json IS NOT NULL FROM sampler_request_recipe"
		args := []any{page}
		if after != nil {
			query += " WHERE (step_id, recipe_id) > ($2, $3)"
			args = append(args, after.StepID, after.RecipeID)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY step_id, recipe_id LIMIT $1", args...)
		if err != nil {
			return step, err
		}
		var steps, recipes pq.StringArray
		for rows.Next() {
			var key recipeKey
			var legacy bool
			if err := rows.Scan(&key.StepID, &key.RecipeID, &legacy); err != nil {
				rows.Close()
				return step, err
			}
			step.Next = &key
			if legacy {
				steps, recipes = append(steps, key.StepID.String()), append(recipes, key.RecipeID.String())
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		if len(steps) == 0 {
			return step, nil
		}

		rows, err = tx.QueryContext(ctx, `
			SELECT r.step_id, r.recipe_id, r.request_json::text, r.api, r.connection, r.provider_model, r.url, r.profile_id,
				r.projection_key, r.context_id, r.source_context_id, r.prefix_ids, r.suffix_ids
			FROM sampler_request_recipe r JOIN unnest($1::uuid[], $2::uuid[]) AS k(step_id, recipe_id) USING (step_id, recipe_id)
			WHERE r.request_json IS NOT NULL FOR UPDATE OF r SKIP LOCKED`, steps, recipes)
		if err != nil {
			return step, err
		}
		var converted []convertedRecipe
		for rows.Next() {
			var c convertedRecipe
			var wire string
			var columns recipeColumns
			if err := rows.Scan(&c.key.StepID, &c.key.RecipeID, &wire, &columns.api, &columns.connection, &columns.providerModel,
				&columns.url, &columns.profileID, &columns.projectionKey, &columns.contextID, &columns.sourceContextID,
				&columns.prefixIDs, &columns.suffixIDs); err != nil {
				rows.Close()
				return step, err
			}
			if err := c.convert(wire, columns); err != nil {
				rows.Close()
				return step, fmt.Errorf("convert recipe %s of step %s: %w", c.key.RecipeID, c.key.StepID, err)
			}
			converted = append(converted, c)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		step.Skipped = int64(len(steps) - len(converted))
		if len(converted) == 0 {
			return step, nil
		}
		var convertedSteps, convertedRecipes pq.StringArray
		var requests pq.ByteaArray
		var retryContexts, retryEfforts []sql.NullString
		for _, c := range converted {
			convertedSteps, convertedRecipes = append(convertedSteps, c.key.StepID.String()), append(convertedRecipes, c.key.RecipeID.String())
			requests, retryContexts, retryEfforts = append(requests, c.request), append(retryContexts, c.retryContextID), append(retryEfforts, c.retryPendingEffort)
		}
		updated, err := tx.ExecContext(ctx, `UPDATE sampler_request_recipe r
			SET request_json = NULL, request_proto = u.request, retry_context_id = u.retry_context, retry_pending_effort = u.retry_effort
			FROM unnest($1::uuid[], $2::uuid[], $3::bytea[], $4::text[], $5::text[]) AS u(step_id, recipe_id, request, retry_context, retry_effort)
			WHERE r.step_id = u.step_id AND r.recipe_id = u.recipe_id`,
			convertedSteps, convertedRecipes, requests, pq.Array(retryContexts), pq.Array(retryEfforts))
		if err != nil {
			return step, err
		}
		step.Rows, err = updated.RowsAffected()
		return step, err
	}
}

func (c *convertedRecipe) convert(wire string, columns recipeColumns) error {
	var legacy legacyRecipe
	if err := decodeStrict(wire, &legacy); err != nil {
		return err
	}
	if legacy.API != columns.api || legacy.Connection != columns.connection || legacy.ProviderModel != columns.providerModel ||
		legacy.URL != columns.url || legacy.ProfileID != columns.profileID || legacy.ProjectionKey != columns.projectionKey ||
		legacy.ContextID != columns.contextID.String || legacy.SourceContextID != columns.sourceContextID.String ||
		!slices.Equal(legacy.PrefixIDs, columns.prefixIDs) || !slices.Equal(legacy.SuffixIDs, columns.suffixIDs) {
		return errors.New("its JSON disagrees with its columns")
	}
	request := &intentrecord.ProviderRequest{ProtocolHeaders: legacy.Headers, RouteHeaders: legacy.ExtraHeaders}
	if control := legacy.CompactionControl; control != nil {
		settings, err := control.settings(legacy.API)
		if err != nil {
			return err
		}
		request.CompactionSettings = settings
	}
	// The Sampler retried a JSON recipe only while it named both its native context and its source control.
	if control := legacy.SourceControl; control != nil && legacy.SourceNativeContextID != "" {
		c.retryContextID = sql.NullString{String: legacy.SourceNativeContextID, Valid: true}
		if control.PendingEffort != nil {
			c.retryPendingEffort = sql.NullString{String: *control.PendingEffort, Valid: true}
		}
		request.RetryExecutionSnapshot = control.ExecutionSnapshot.proto()
	}
	var err error
	c.request, err = marshal(request)
	return err
}

// A route without a replacement message_role stored no role; the proto writer stores it as unspecified.
var legacyChatRoles = map[string]intentrecord.ChatRole{
	"":          intentrecord.ChatRole_CHAT_ROLE_UNSPECIFIED,
	"assistant": intentrecord.ChatRole_CHAT_ROLE_ASSISTANT,
	"user":      intentrecord.ChatRole_CHAT_ROLE_USER,
}

func (control *legacyCompactionControl) settings(api string) (*intentrecord.CompactionSettings, error) {
	switch api {
	case "anthropic_messages":
		return &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_AnthropicMessages{
			AnthropicMessages: &intentrecord.AnthropicCompactionSettings{
				KeepRecentTurns: control.KeepRecentTurns, PerMessageEffort: control.PerMessageEffort,
			},
		}}, nil
	case "chat_completions":
		role, ok := legacyChatRoles[control.ReplacementRole]
		if !ok {
			return nil, fmt.Errorf("compaction control has unknown replacement role %q", control.ReplacementRole)
		}
		return &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_ChatCompletions{
			ChatCompletions: &intentrecord.ChatCompactionSettings{
				KeepRecentTokens: control.KeepRecentTokens, ReplacementRole: role, ReplacementTemplate: control.ReplacementTemplate,
			},
		}}, nil
	default:
		return nil, fmt.Errorf("%s recipe has compaction control", api)
	}
}

// proto is nil for a recipe without an execution snapshot.
func (snapshot *legacyExecutionSnapshot) proto() *conversationstate.ExecutionSnapshot {
	if snapshot == nil {
		return nil
	}
	stored := &conversationstate.ExecutionSnapshot{}
	for _, cell := range snapshot.Cells {
		stored.Cells = append(stored.Cells, &conversationstate.ExecutionSnapshot_Cell{CellId: cell.CellID, Status: cell.Status})
	}
	for _, process := range snapshot.Processes {
		stored.Processes = append(stored.Processes, &conversationstate.ExecutionSnapshot_Process{
			SessionId: process.SessionID, Status: process.Status, Tty: process.TTY, ExitCode: process.ExitCode,
		})
	}
	return stored
}
