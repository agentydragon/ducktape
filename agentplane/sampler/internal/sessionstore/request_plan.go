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
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

func (conversation *Conversation) projectHistory(ctx context.Context, tx *sql.Tx, store *contentdb.Store, key providerrequest.ProjectionKey, project func(int) ([]json.RawMessage, error)) (string, string, error) {
	native := conversation.Context()
	source := conversation.storedContexts[native]
	if source.Count != native.RecordCount() {
		return "", "", fmt.Errorf("request source context has uncommitted records")
	}
	previous, err := sqlcdb.New(tx).PreviousProjection(ctx, conversation.ID, string(key))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	start := 0
	head := ""
	if previous.SourceContextID != nil {
		extends, err := store.ContextExtends(source.Head, *previous.SourceContextID)
		if err != nil {
			return "", "", err
		}
		if extends {
			if start, err = store.ContextItemCount(*previous.SourceContextID); err != nil {
				return "", "", err
			}
			head = deref(previous.ContextID)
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
	row, err := sqlcdb.New(tx).PreviousRequest(ctx, conversationID, string(kind))
	if errors.Is(err, sql.ErrNoRows) {
		return ProviderRequest{}, nil
	}
	if err != nil {
		return ProviderRequest{}, err
	}
	request := ProviderRequest{ProfileID: content.ContentID(row.ProfileID), ContextID: deref(row.ContextID)}
	for _, id := range row.PrefixIds {
		request.PrefixIDs = append(request.PrefixIDs, content.ContentID(id))
	}
	return request, nil
}

// providerRoutes reads every route the conversation's recipes recorded, including retired routes.
func providerRoutes(ctx context.Context, tx *sql.Tx, conversationID string) ([]ProviderRequest, error) {
	rows, err := sqlcdb.New(tx).ProviderRoutes(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	routes := make([]ProviderRequest, 0, len(rows))
	for _, row := range rows {
		routes = append(routes, ProviderRequest{
			API: protocol.APIStyle(row.Api), Connection: row.Connection, ProviderModel: row.ProviderModel, URL: row.URL,
			ProjectionKey: providerrequest.ProjectionKey(row.ProjectionKey),
		})
	}
	return routes, nil
}
