package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/internal/contentdb"
	"github.com/lib/pq"
)

func (conversation *Conversation) projectHistory(ctx context.Context, tx *sql.Tx, store *contentdb.Store, key providerrequest.ProjectionKey, project func(int) ([]json.RawMessage, error)) (string, string, error) {
	native := conversation.Context()
	source := conversation.storedContexts[native]
	if source.Count != native.RecordCount() {
		return "", "", fmt.Errorf("request source context has uncommitted records")
	}
	var previousSource, previousView sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT r.source_context_id,r.context_id
		FROM sampler_provider_attempt a
		JOIN sampler_request_recipe r ON (r.step_id,r.recipe_id)=(a.step_id,a.recipe_id)
		WHERE a.conversation_id=$1 AND a.request_position IS NOT NULL AND r.projection_key=$2 AND r.source_context_id IS NOT NULL
		ORDER BY a.request_position DESC LIMIT 1`, conversation.ID, key).Scan(&previousSource, &previousView)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	start := 0
	head := ""
	if previousSource.Valid {
		extends, err := store.ContextExtends(source.Head, previousSource.String)
		if err != nil {
			return "", "", err
		}
		if extends {
			if start, err = store.ContextItemCount(previousSource.String); err != nil {
				return "", "", err
			}
			head = previousView.String
			var projectedCount int
			if projectedCount, err = store.ContextItemCount(head); err != nil {
				return "", "", err
			}
			if projectedCount != start {
				return "", "", fmt.Errorf("request projection lost source record alignment")
			}
		}
	}
	records, err := project(start)
	if err != nil {
		return "", "", err
	}
	if start+len(records) != source.Count {
		return "", "", fmt.Errorf("request projection changed native record cardinality")
	}
	ids := make([]content.ContentID, 0, len(records))
	for _, record := range records {
		id, err := providerrequest.StoreRecord(store, native.API(), record)
		if err != nil {
			return "", "", err
		}
		ids = append(ids, id)
	}
	head, err = store.AppendContextIDs(native.API(), head, start, ids)
	return source.Head, head, err
}

func previousRequest(ctx context.Context, tx *sql.Tx, conversationID string, kind PendingIntentKind) (ProviderRequest, error) {
	var request ProviderRequest
	var context sql.NullString
	var prefix pq.StringArray
	err := tx.QueryRowContext(ctx, `SELECT r.profile_id,r.context_id,r.prefix_ids
		FROM sampler_provider_attempt a
		JOIN sampler_request_recipe r ON (r.step_id,r.recipe_id)=(a.step_id,a.recipe_id)
		JOIN sampler_model_step step ON step.step_id=a.step_id
		WHERE a.conversation_id=$1 AND a.request_position IS NOT NULL AND ($2='' OR step.kind=$2)
		ORDER BY a.request_position DESC LIMIT 1`, conversationID, string(kind)).Scan(&request.ProfileID, &context, &prefix)
	if errors.Is(err, sql.ErrNoRows) {
		return ProviderRequest{}, nil
	}
	for _, id := range prefix {
		request.PrefixIDs = append(request.PrefixIDs, content.ContentID(id))
	}
	request.ContextID = context.String
	return request, err
}

// providerRoutes reads one saved recipe per preparation, including retired routes.
// Decode in Go so unrelated opaque fields cannot fail PostgreSQL Unicode conversion.
func providerRoutes(ctx context.Context, tx *sql.Tx, conversationID string) ([]ProviderRequest, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.request_json,r.projection_key
		FROM sampler_model_step step
		JOIN sampler_request_recipe r ON r.step_id=step.step_id
		WHERE step.conversation_id=$1`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := make(map[[5]string]bool)
	var routes []ProviderRequest
	for rows.Next() {
		var raw []byte
		var key providerrequest.ProjectionKey
		if err := rows.Scan(&raw, &key); err != nil {
			return nil, err
		}
		var request ProviderRequest
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		routeKey := [5]string{string(request.API), request.Connection, request.ProviderModel, request.URL, string(key)}
		if !seen[routeKey] {
			seen[routeKey] = true
			routes = append(routes, ProviderRequest{API: request.API, Connection: request.Connection, ProviderModel: request.ProviderModel, URL: request.URL, ProjectionKey: key})
		}
	}
	return routes, rows.Err()
}
