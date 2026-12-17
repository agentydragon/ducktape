package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

func prepareProviderRequest(ctx context.Context, tx *sql.Tx, conversation *Conversation, metadata ProviderRequest, preparation providerrequest.Preparation) (ProviderRequest, error) {
	if metadata.API != samplersettings.API(preparation.Model) || metadata.API != conversation.API {
		return ProviderRequest{}, protocol.ErrInvalid
	}
	native, err := providerrequest.For(metadata.API)
	if err != nil {
		return ProviderRequest{}, err
	}
	store := newContentDB(ctx, tx)
	policy := native.FreezePolicy()
	var previousKind PendingIntentKind
	if policy.SamplingOnly {
		previousKind = PendingIntentSampling
	}
	previous, err := previousRequest(ctx, tx, conversation.ID, previousKind)
	if err != nil {
		return ProviderRequest{}, err
	}
	snapshot := providerrequest.Snapshot{API: conversation.API, PreviousProfileID: previous.ProfileID}
	if conversation.Instructions != nil {
		instructions := *conversation.Instructions
		snapshot.Instructions = &instructions
	}
	if policy.FirstPrefix && previous.ProfileID != "" {
		refs := previous.PrefixIDs
		if len(refs) == 0 {
			refs, err = store.LoadContext(previous.ContextID)
			if err != nil {
				return ProviderRequest{}, err
			}
		}
		if len(refs) > 0 {
			snapshot.PreviousFirstID = refs[0]
		}
	}
	if snapshot.Continuation, err = native.Continuation(conversation.Context(), conversation.Transcript); err != nil {
		return ProviderRequest{}, err
	}
	recipe, err := providerrequest.Prepare(store, snapshot, preparation)
	if err != nil {
		return ProviderRequest{}, err
	}
	metadata.ProfileID = recipe.ProfileID
	metadata.PrefixIDs = append(metadata.PrefixIDs, recipe.PrefixIDs...)
	if recipe.SuffixIDs != nil {
		metadata.SuffixIDs = recipe.SuffixIDs
	}
	switch history := recipe.History.(type) {
	case providerrequest.Complete:
		metadata.ContextID, err = store.StoreContext(metadata.API, history.IDs)
	case providerrequest.Projection:
		metadata.ProjectionKey = history.Key
		source := conversation.Context()
		project := func(start int) ([]json.RawMessage, error) {
			return native.ProjectRecords(source, preparation.Model, start)
		}
		metadata.SourceContextID, metadata.ContextID, err = conversation.projectHistory(ctx, tx, store, history.Key, project)
	default:
		return ProviderRequest{}, protocol.ErrInvalid
	}
	if err != nil {
		return ProviderRequest{}, err
	}
	return metadata, nil
}

// ProviderRequestProjectionMatches reports whether a retained provider request uses the current
// route's history projection. The builder owns the projection vocabulary; Store retains its committed key.
func ProviderRequestProjectionMatches(config *samplerconfig.Model, request *ProviderRequest) bool {
	return request != nil && providerrequest.ProjectionFor(config) == request.ProjectionKey
}

func (r *ProviderRequest) allHeaders() map[string]string {
	headers := make(map[string]string, len(r.Headers)+len(r.ExtraHeaders))
	maps.Copy(headers, r.ExtraHeaders)
	maps.Copy(headers, r.Headers)
	return headers
}

// providerRequestHeadersWithoutAuthentication removes credentials from dispatch evidence.
func providerRequestHeadersWithoutAuthentication(headers map[string]string) map[string]string {
	result := make(map[string]string, len(headers))
	for name, value := range headers {
		switch strings.ToLower(name) {
		case "authorization", "proxy-authorization", "x-api-key", "api-key", "x-auth-token", "x-access-token":
			continue
		}
		result[name] = value
	}
	return result
}

// ProviderRequestIntent builds only durable provider metadata. Authentication and network
// dispatch remain in the runtime adapter after this request is committed.
func ProviderRequestIntent(kind PendingIntentKind, connection *samplerconfig.Connection, config *samplerconfig.Model) IntentPayload {
	api := samplersettings.API(config)
	var dispatch providerrequest.Dispatch
	// An unknown API fails later, when the Store prepares the request.
	if native, err := providerrequest.For(api); err == nil {
		dispatch = native.Dispatch(config, kind == PendingIntentCompaction)
	}
	request := IntentPayload{Kind: kind, ProviderRequest: &ProviderRequest{
		API: api, Connection: config.GetConnection(), ProviderModel: config.GetProviderModel(), Method: http.MethodPost,
		URL: strings.TrimRight(connection.GetBaseUrl(), "/") + dispatch.Path, Headers: dispatch.Headers, ExtraHeaders: config.GetExtraHeaders(),
	}}
	if kind == PendingIntentCompaction {
		request.ProjectionKey = providerrequest.ProjectionFor(config)
		request.CompactionControl = dispatch.CompactionControl
	}
	return request
}
