package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/internal/contentdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

func renderProviderRequest(store *contentdb.Reader, request ProviderRequest) ([]byte, error) {
	ids, err := store.LoadContext(request.ContextID)
	if err != nil {
		return nil, err
	}
	ids = append(append(append([]content.ContentID{}, request.PrefixIDs...), ids...), request.SuffixIDs...)
	roots := append([]content.ContentID{request.ProfileID}, ids...)
	if err := store.Prefetch(roots); err != nil {
		return nil, err
	}
	return providerrequest.Render(store, request.API, request.ProfileID, ids)
}

// renderStartedProviderRequest uses the recipe committed by the begin transaction. On failure the
// intent remains durable for normal provider recovery. The caller has not sent a request yet.
func (s *Store) renderStartedProviderRequest(ctx context.Context, owner Owner, id string, request *ProviderRequest) (string, []byte, error) {
	if request == nil {
		return id, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	checkpoint := turnCheckpoint(ctx)
	if checkpoint != nil && checkpoint.owner != owner {
		checkpoint = nil
	}
	var body []byte
	var reader *contentdb.Reader
	err := postgres.ReadTransaction(ctx, s.db, sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) error {
		if checkpoint != nil {
			reader = contentdb.NewCachedReader(ctx, tx, samplerContentReferences, checkpoint.providerContent.Load())
		} else {
			reader = &newContentDB(ctx, tx).Reader
		}
		var err error
		body, err = renderProviderRequest(reader, *request)
		if err != nil {
			return err
		}
		// Rendering can take time for long contexts. Check the attempt and owner again from
		// the current committed state before returning the bytes for dispatch.
		ready, err := sqlcdb.New(tx).ProviderRequestReady(ctx, sqlcdb.ProviderRequestReadyParams{
			ConversationID: owner.ConversationID, Holder: owner.Token, Generation: int32(owner.Generation), IntentID: id,
		})
		if err != nil {
			return err
		}
		if !ready {
			return protocol.ErrPrecondition
		}
		return checkInterrupt(ctx, tx, owner)
	})
	var workingSet *contentdb.WorkingSet
	var reads contentdb.WorkingSetReads
	if err == nil {
		if checkpoint != nil {
			workingSet, reads = reader.TakeWorkingSet(s.workingSetBytes, s.workingSetEntries)
		}
		err = ctx.Err()
	}
	if err != nil {
		return id, nil, fmt.Errorf("render committed provider request %s: %w", id, err)
	}
	if checkpoint != nil {
		checkpoint.providerContent.Store(workingSet)
		samplermetrics.ProviderRenderCache(ctx, reads.Reused, reads.Fetched, reads.HadPrevious, workingSet == nil)
	}
	return id, body, nil
}

// optionalID stores an empty ID as SQL NULL.
func optionalID(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

type StoredProviderRequest struct {
	Kind          PendingIntentKind
	API           protocol.APIStyle
	Connection    string
	ProviderModel string
	RequestID     string
	ContextID     string
	ProfileID     content.ContentID
	Method        string
	URL           string
	Headers       map[string]string
	Body          []byte
}

// Authorization is rooted in Session ownership; content hashes are never public read handles.
func (s *Store) LoadProviderRequest(ctx context.Context, sessionID, ownerKey, requestID string) (*StoredProviderRequest, error) {
	if _, err := uuid.Parse(requestID); err != nil {
		return nil, protocol.ErrMissing
	}
	var result *StoredProviderRequest
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		row, err := sqlcdb.New(tx).OwnedProviderRequest(ctx, sessionID, ownerKey, requestID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return protocol.ErrMissing
			}
			return err
		}
		intent, err := decodeProviderIntentRequest(PendingIntentKind(row.Kind), row.Request, row.RecipeProto)
		if err != nil {
			return err
		}
		if intent.ProviderRequest == nil || intent.ProfileID == "" {
			return protocol.ErrMissing
		}
		body, err := renderProviderRequest(&newContentDB(ctx, tx).Reader, *intent.ProviderRequest)
		if err != nil {
			return err
		}
		result = &StoredProviderRequest{
			Kind: intent.Kind, API: intent.API, Connection: intent.Connection, ProviderModel: intent.ProviderModel,
			RequestID: requestID, ContextID: intent.ContextID, ProfileID: intent.ProfileID,
			Method: intent.Method, URL: intent.URL, Headers: intent.allHeaders(), Body: body,
		}
		return nil
	})
	return result, err
}

func contentIDArray(ids []content.ContentID) []string {
	values := make([]string, 0, len(ids))
	for _, id := range ids {
		values = append(values, string(id))
	}
	return values
}
