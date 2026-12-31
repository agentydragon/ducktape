package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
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
	if snapshot.Continuation, err = native.Continuation(conversation.Context()); err != nil {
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
	headers := make(map[string]string, len(r.ProtocolHeaders)+len(r.RouteHeaders))
	maps.Copy(headers, r.RouteHeaders)
	maps.Copy(headers, r.ProtocolHeaders)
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
		API: api, Connection: config.GetConnection(), ProviderModel: config.GetProviderModel(),
		URL: strings.TrimRight(connection.GetBaseUrl(), "/") + dispatch.Path, ProtocolHeaders: dispatch.Headers, RouteHeaders: config.GetExtraHeaders(),
	}}
	if kind == PendingIntentCompaction {
		request.ProjectionKey = providerrequest.ProjectionFor(config)
		request.CompactionSettings = dispatch.CompactionSettings
	}
	return request
}

// encodeProviderIntentRequest is the stored request of a sampling or compaction intent: the ProviderRequest its
// recipe stores beside its columns, or the NoProviderRequest an intent without one stores itself.
func encodeProviderIntentRequest(request IntentPayload) ([]byte, error) {
	if request.ProviderRequest == nil {
		return proto.Marshal(&intentrecord.NoProviderRequest{})
	}
	stored := &intentrecord.ProviderRequest{
		ProtocolHeaders: request.ProtocolHeaders, RouteHeaders: request.RouteHeaders, CompactionSettings: request.CompactionSettings,
	}
	if condition := request.RetryCondition; condition != nil {
		stored.RetryExecutionSnapshot = condition.ExecutionSnapshot
	}
	return proto.Marshal(stored)
}

// loadProviderIntentRequest reads a sampling or compaction intent's request from its own JSON, which an earlier
// release recorded when it differed from the recipe, and its attempt's recipe, if it has one.
func loadProviderIntentRequest(ctx context.Context, q *sqlcdb.Queries, kind PendingIntentKind, intentJSON []byte, stepID string, recipeID *string) (IntentPayload, error) {
	var recipe *sqlcdb.SamplerRequestRecipe
	if recipeID != nil {
		row, err := q.ProviderRecipe(ctx, stepID, *recipeID)
		if err != nil {
			return IntentPayload{}, err
		}
		recipe = &row
	}
	return decodeProviderIntentRequest(kind, intentJSON, recipe)
}

// decodeProviderIntentRequest reads a sampling or compaction intent's request from its recipe's columns and binary
// request or, for one written before requests were protos, from the intent's or the recipe's JSON. An intent with
// none stores a NoProviderRequest.
func decodeProviderIntentRequest(kind PendingIntentKind, intentJSON []byte, recipe *sqlcdb.SamplerRequestRecipe) (IntentPayload, error) {
	requestJSON := intentJSON
	if requestJSON == nil && recipe != nil {
		requestJSON = recipe.RequestJson
	}
	switch {
	case recipe != nil && recipe.RequestProto != nil:
		request, err := providerRequestFrom(recipe)
		if err != nil {
			return IntentPayload{}, err
		}
		return IntentPayload{Kind: kind, ProviderRequest: request}, nil
	case requestJSON != nil:
		var request IntentPayload
		if err := json.Unmarshal(requestJSON, &request); err != nil {
			return IntentPayload{}, err
		}
		if request.ProviderRequest != nil {
			var pin struct {
				ContextID         string                   `json:"source_native_context_id"`
				SourceControl     *legacySourceControl     `json:"source_control"`
				CompactionControl *legacyCompactionControl `json:"compaction_control"`
			}
			if err := json.Unmarshal(requestJSON, &pin); err != nil {
				return IntentPayload{}, err
			}
			if pin.ContextID != "" && pin.SourceControl != nil {
				request.RetryCondition = pin.SourceControl.retryCondition(pin.ContextID)
			}
			if pin.CompactionControl != nil {
				settings, err := pin.CompactionControl.settings(request.API)
				if err != nil {
					return IntentPayload{}, err
				}
				request.CompactionSettings = settings
			}
		}
		return request, nil
	default:
		return IntentPayload{Kind: kind}, nil
	}
}

func providerRequestFrom(recipe *sqlcdb.SamplerRequestRecipe) (*ProviderRequest, error) {
	api := protocol.APIStyle(recipe.Api)
	if _, err := providerrequest.For(api); err != nil {
		return nil, fmt.Errorf("stored provider request has unknown API %q", recipe.Api)
	}
	stored := &intentrecord.ProviderRequest{}
	if err := proto.Unmarshal(recipe.RequestProto, stored); err != nil {
		return nil, fmt.Errorf("decode stored provider request: %w", err)
	}
	request := &ProviderRequest{
		API: api, Connection: recipe.Connection, ProviderModel: recipe.ProviderModel, URL: recipe.URL,
		ProtocolHeaders: stored.GetProtocolHeaders(), RouteHeaders: stored.GetRouteHeaders(), ContextID: deref(recipe.ContextID),
		ProfileID: content.ContentID(recipe.ProfileID), SourceContextID: deref(recipe.SourceContextID),
		ProjectionKey: providerrequest.ProjectionKey(recipe.ProjectionKey), PrefixIDs: contentIDsFrom(recipe.PrefixIds),
		SuffixIDs: contentIDsFrom(recipe.SuffixIds), CompactionSettings: stored.GetCompactionSettings(),
	}
	if recipe.RetryContextID != nil {
		request.RetryCondition = &RetryCondition{
			ContextID: *recipe.RetryContextID, PendingEffort: recipe.RetryPendingEffort, ExecutionSnapshot: stored.GetRetryExecutionSnapshot(),
		}
	}
	return request, nil
}

// contentIDsFrom is nil for no IDs, as a JSON request without them decoded.
func contentIDsFrom(values []string) []content.ContentID {
	if len(values) == 0 {
		return nil
	}
	ids := make([]content.ContentID, 0, len(values))
	for _, value := range values {
		ids = append(ids, content.ContentID(value))
	}
	return ids
}

// legacyCompactionControl is a JSON request's compaction_control. Its chat_user_messages_only marked the releases
// that kept only user messages; every release since Dec 30 does, so it is not read.
type legacyCompactionControl struct {
	KeepRecentTurns     int32  `json:"keep_recent_turns"`
	KeepRecentTokens    int32  `json:"keep_recent_tokens"`
	PerMessageEffort    bool   `json:"per_message_effort"`
	ReplacementRole     string `json:"replacement_role"`
	ReplacementTemplate string `json:"replacement_template"`
}

// A route without a replacement message_role stored no role; the proto writer stores it as unspecified.
var legacyChatRoles = map[string]intentrecord.ChatRole{
	"":          intentrecord.ChatRole_CHAT_ROLE_UNSPECIFIED,
	"assistant": intentrecord.ChatRole_CHAT_ROLE_ASSISTANT,
	"user":      intentrecord.ChatRole_CHAT_ROLE_USER,
}

func (control *legacyCompactionControl) settings(api protocol.APIStyle) (*intentrecord.CompactionSettings, error) {
	switch api {
	case protocol.APIStyleAnthropicMessages:
		return &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_AnthropicMessages{
			AnthropicMessages: &intentrecord.AnthropicCompactionSettings{
				KeepRecentTurns: control.KeepRecentTurns, PerMessageEffort: control.PerMessageEffort,
			},
		}}, nil
	case protocol.APIStyleChatCompletions:
		role, ok := legacyChatRoles[control.ReplacementRole]
		if !ok {
			return nil, fmt.Errorf("JSON compaction settings have unknown replacement role %q", control.ReplacementRole)
		}
		return &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_ChatCompletions{
			ChatCompletions: &intentrecord.ChatCompactionSettings{
				KeepRecentTokens: control.KeepRecentTokens, ReplacementRole: role, ReplacementTemplate: control.ReplacementTemplate,
			},
		}}, nil
	default:
		return nil, fmt.Errorf("JSON %s request has compaction settings", api)
	}
}

// legacySourceControl is a JSON request's source_control.
type legacySourceControl struct {
	PendingEffort     *string                 `json:"pending_effort,omitempty"`
	ExecutionSnapshot *modelExecutionSnapshot `json:"execution_snapshot,omitempty"`
}

func (pin *legacySourceControl) retryCondition(contextID string) *RetryCondition {
	condition := &RetryCondition{ContextID: contextID, PendingEffort: pin.PendingEffort}
	if snapshot := pin.ExecutionSnapshot; snapshot != nil {
		condition.ExecutionSnapshot = &conversationstate.ExecutionSnapshot{}
		for _, cell := range snapshot.Cells {
			condition.ExecutionSnapshot.Cells = append(condition.ExecutionSnapshot.Cells,
				&conversationstate.ExecutionSnapshot_Cell{CellId: cell.CellID, Status: string(cell.Status)})
		}
		for _, process := range snapshot.Processes {
			stored := &conversationstate.ExecutionSnapshot_Process{
				SessionId: int64(process.SessionID), Status: string(process.Status), Tty: process.TTY,
			}
			if process.ExitCode != nil {
				stored.ExitCode = new(int32(*process.ExitCode))
			}
			condition.ExecutionSnapshot.Processes = append(condition.ExecutionSnapshot.Processes, stored)
		}
	}
	return condition
}
