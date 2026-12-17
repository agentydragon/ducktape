package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/internal/contentdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"github.com/lib/pq"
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
		var ready bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM sampler_conversation c
			JOIN sampler_intent i ON i.conversation_id=c.id AND i.generation=c.generation
			JOIN sampler_provider_attempt a ON a.intent_id=i.id
			WHERE c.id=$1 AND c.owner=$2 AND c.generation=$3 AND c.lease_until>clock_timestamp()
				AND c.pending_intent_id=i.id AND c.pending_intent_kind=i.effect_kind
				AND i.id=$4 AND i.result_json IS NULL AND a.lease_until>clock_timestamp()
		)`, owner.ConversationID, owner.Token, owner.Generation, id).Scan(&ready)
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
			workingSet, reads = reader.TakeWorkingSet()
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

func saveProviderRequest(ctx context.Context, tx *sql.Tx, id, conversationID string, request *ProviderRequest) error {
	if request == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sampler_model_request(id,conversation_id,context_id,profile_id,source_context_id,projection_key,prefix_ids,suffix_ids) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, conversationID, nullableContextID(request.ContextID), request.ProfileID,
		nullableContextID(request.SourceContextID), request.ProjectionKey, contentIDArray(request.PrefixIDs), contentIDArray(request.SuffixIDs))
	return err
}

func nullableContextID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

type StoredProviderRequest struct {
	RequestID string
	ContextID string
	ProfileID content.ContentID
	Method    string
	URL       string
	Headers   map[string]string
	Body      []byte
}

// Authorization is rooted in Session ownership; content hashes are never public read handles.
func (s *Store) LoadProviderRequest(ctx context.Context, sessionID, ownerKey, requestID string) (*StoredProviderRequest, error) {
	if _, err := uuid.Parse(requestID); err != nil {
		return nil, protocol.ErrMissing
	}
	var result *StoredProviderRequest
	err := s.transaction(ctx, "sampler.load_provider_request", func(ctx context.Context, tx *sql.Tx) error {
		var raw []byte
		if err := tx.QueryRowContext(ctx, `SELECT r.request_json FROM sampler_provider_attempt a
			JOIN sampler_request_recipe r ON (r.step_id,r.recipe_id)=(a.step_id,a.recipe_id)
			JOIN sampler_model_step step ON step.step_id=a.step_id
			JOIN sampler_session s ON s.conversation_id=step.conversation_id
			WHERE s.id=$1 AND COALESCE(s.service_spiffe_id,s.account_uid)=$2 AND a.intent_id=$3`, sessionID, ownerKey, requestID).Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return protocol.ErrMissing
			}
			return err
		}
		var intent IntentPayload
		if err := json.Unmarshal(raw, &intent); err != nil {
			return err
		}
		if intent.ProviderRequest == nil || intent.ProfileID == "" {
			return protocol.ErrMissing
		}
		body, err := renderProviderRequest(&newContentDB(ctx, tx).Reader, *intent.ProviderRequest)
		if err != nil {
			return err
		}
		result = &StoredProviderRequest{RequestID: requestID, ContextID: intent.ContextID, ProfileID: intent.ProfileID, Method: intent.Method, URL: intent.URL, Headers: intent.allHeaders(), Body: body}
		return nil
	})
	return result, err
}

func contentIDArray(ids []content.ContentID) pq.StringArray {
	values := make(pq.StringArray, 0, len(ids))
	for _, id := range ids {
		values = append(values, string(id))
	}
	return values
}
