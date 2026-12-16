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
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

func prepareProviderRequest(ctx context.Context, tx *sql.Tx, conversation *Conversation, metadata ProviderRequest, preparation providerrequest.Preparation) (ProviderRequest, error) {
	if metadata.API != samplersettings.API(preparation.Model) || metadata.API != conversation.API {
		return ProviderRequest{}, protocol.ErrInvalid
	}
	store := newContentDB(ctx, tx)
	var previousKind PendingIntentKind
	if metadata.API == protocol.APIStyleChatCompletions {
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
	if (metadata.API == protocol.APIStyleResponses || metadata.API == protocol.APIStyleChatCompletions) && previous.ProfileID != "" {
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
	if metadata.API == protocol.APIStyleAnthropicMessages {
		source, ok := conversation.Context().(*anthropic.Context)
		if !ok {
			return ProviderRequest{}, protocol.ErrInvalid
		}
		snapshot.PreviousMessageID = anthropic.PreviousMessageID(source)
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
		var project func(int) ([]json.RawMessage, error)
		switch metadata.API {
		case protocol.APIStyleResponses:
			source := conversation.Context().(*responses.Context)
			project = func(start int) ([]json.RawMessage, error) {
				return source.ProjectRecords(start, samplersettings.Dialect(preparation.Model), samplersettings.ExecEncoding(preparation.Model))
			}
		case protocol.APIStyleAnthropicMessages:
			project = conversation.Context().(*anthropic.Context).ProjectRecords
		case protocol.APIStyleChatCompletions:
			project = conversation.Context().(*chatcompletions.Context).ProjectRecords
		default:
			return ProviderRequest{}, protocol.ErrInvalid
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
	path := "/v1/responses"
	var headers map[string]string
	api := samplersettings.API(config)
	switch api {
	case protocol.APIStyleAnthropicMessages:
		path = "/v1/messages"
		headers = anthropic.Headers(config.GetAnthropicMessages())
	case protocol.APIStyleResponses:
		headers = responses.Headers(samplersettings.Dialect(config), kind == PendingIntentCompaction)
	case protocol.APIStyleChatCompletions:
		path = chatcompletions.Path
		headers = chatcompletions.Headers()
	}
	request := IntentPayload{Kind: kind, ProviderRequest: &ProviderRequest{
		API: api, Connection: config.GetConnection(), ProviderModel: config.GetProviderModel(), Method: http.MethodPost,
		URL: strings.TrimRight(connection.GetBaseUrl(), "/") + path, Headers: headers, ExtraHeaders: config.GetExtraHeaders(),
	}}
	if kind == PendingIntentCompaction {
		request.ProjectionKey = providerrequest.ProjectionFor(config)
		if compaction := config.GetChatCompaction(); api == protocol.APIStyleChatCompletions && compaction != nil {
			request.CompactionControl = &CompactionControl{
				KeepRecentTokens:     int(compaction.GetKeepRecentTokens()),
				ChatUserMessagesOnly: true,
				ReplacementRole:      compaction.GetReplacement().GetRole(),
				ReplacementTemplate:  compaction.GetReplacement().GetTemplate(),
			}
		}
		if messages := config.GetAnthropicMessages(); api == protocol.APIStyleAnthropicMessages && messages.GetCompaction() != nil {
			request.CompactionControl = &CompactionControl{
				KeepRecentTurns:  int(messages.GetCompaction().GetKeepRecentTurns()),
				PerMessageEffort: messages.GetPerMessageEffort(),
			}
		}
	}
	return request
}
