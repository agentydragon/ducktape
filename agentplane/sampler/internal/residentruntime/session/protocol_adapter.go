package session

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// providerAttribution is what a provider call is attributed to: the Session and the Identity the
// Dispatcher recorded it as executing as.
type providerAttribution struct {
	SessionID string
	Identity  *identitypb.Identity
	// StepID, AttemptID and AttemptNo name the provider call: the request shared by its retries, this
	// attempt's intent, and its number in the step. Only the LLM ingress receives them.
	StepID    string
	AttemptID string
	AttemptNo int
}

// providerAuthorization is the Authorization value and the attribution headers of one provider
// call. Agentplane's LLM ingress is called as a delegating actor for the Session's execution
// Identity, and also receives the call's step and attempt.
func providerAuthorization(connection *samplerconfig.Connection, attribution providerAttribution) (string, map[string]string, error) {
	authorization, headers, err := sessionAuthorization(connection, attribution)
	if err != nil || samplersettings.AuthType(connection.GetAuth()) != samplersettings.AuthTypeAgentplaneIngress {
		return authorization, headers, err
	}
	if attribution.StepID == "" || attribution.AttemptID == "" || attribution.AttemptNo <= 0 {
		return "", nil, protocol.ErrInvalid
	}
	headers["x-agentplane-step-id"] = attribution.StepID
	headers["x-agentplane-attempt-id"] = attribution.AttemptID
	headers["x-agentplane-attempt-no"] = strconv.Itoa(attribution.AttemptNo)
	return authorization, headers, nil
}

// sessionAuthorization is the Authorization value and the headers that attribute provider calls to the Session
// alone, as a WebSocket handshake does for every call on the socket. A bearer connection is never delegated to.
func sessionAuthorization(connection *samplerconfig.Connection, attribution providerAttribution) (string, map[string]string, error) {
	serviceSVID := samplersettings.UsesServiceSVID(connection)
	credential := ""
	if !serviceSVID {
		var err error
		credential, err = readProviderCredential(connection)
		if err != nil {
			return "", nil, err
		}
	}
	if samplersettings.AuthType(connection.GetAuth()) != samplersettings.AuthTypeAgentplaneIngress {
		return "Bearer " + credential, map[string]string{"x-agentplane-session-id": attribution.SessionID}, nil
	}
	if attribution.Identity == nil || attribution.Identity.GetUid() == "" {
		return "", nil, protocol.ErrInvalid
	}
	encoded, err := auth.EncodeDelegationHeader(&delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: attribution.Identity.GetUid()}},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: attribution.SessionID}},
	})
	if err != nil {
		return "", nil, &protocol.KnownFailureError{Message: "Could not encode the delegation envelope for the provider request.", Evidence: &intentrecord.Failure{Reason: "delegation envelope invalid", Error: err.Error(), Dispatched: new(false)}}
	}
	headers := map[string]string{auth.DelegationMetadataKey: encoded}
	if serviceSVID {
		return "", headers, nil
	}
	return auth.DelegatedScheme + " " + credential, headers, nil
}

type sampleResult struct {
	Records []json.RawMessage
	// Audit is the stored intent result.
	Audit         *intentrecord.ProviderResult
	ContextTokens *int
	// ResponseID is the provider's ID for the response, which a later request can continue.
	ResponseID string
}

// providerSampler makes one provider call for a committed request.
type providerSampler interface {
	Sample(context.Context, *http.Client, *samplerconfig.Connection, []byte, protocol.EvidenceSink, providerAttribution, bool, protocol.ProviderHooks) (*sampleResult, error)
}

// samplerFunc lets a compaction plan keep its adapter's native response for Apply.
type samplerFunc func(context.Context, *http.Client, *samplerconfig.Connection, []byte, protocol.EvidenceSink, providerAttribution, bool, protocol.ProviderHooks) (*sampleResult, error)

func (f samplerFunc) Sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
	return f(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
}

type compactionPlan struct {
	Preparation *providerrequest.Preparation
	// Sampler calls the provider for this compaction and keeps the native response for Apply.
	Sampler providerSampler
	// Apply validates the response Sampler received and returns the replacement context.
	Apply func(intentID string) (protocol.Context, error)
	// ValidateReplacement runs after the environment refresh and before new notifications.
	ValidateReplacement func(protocol.Context) error
}

// These adapters compose native packages with sampler-owned session and route policy.
// Native packages consume snapshots and an evidence sink, never a Store or Runtime.
type protocolAdapter interface {
	providerSampler
	CanAutoCompact(protocol.Context) bool
	PrepareCompaction(*sessionstore.Conversation, *sessionstore.Session, protocol.SessionAttribution, samplersettings.ToolBudgets) (*compactionPlan, error)
}

type (
	responsesAdapter struct{ config *samplerconfig.Model }
	anthropicAdapter struct{ config *samplerconfig.Model }
	chatAdapter      struct{ config *samplerconfig.Model }
)

var adapters = map[protocol.APIStyle]func(*samplerconfig.Model) protocolAdapter{
	protocol.APIStyleResponses:         func(config *samplerconfig.Model) protocolAdapter { return responsesAdapter{config} },
	protocol.APIStyleAnthropicMessages: func(config *samplerconfig.Model) protocolAdapter { return anthropicAdapter{config} },
	protocol.APIStyleChatCompletions:   func(config *samplerconfig.Model) protocolAdapter { return chatAdapter{config} },
}

func adapterFor(config *samplerconfig.Model) (protocolAdapter, error) {
	adapter, ok := adapters[samplersettings.API(config)]
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return adapter(config), nil
}

// requestPreparation captures Session inputs before the Store builds its native request under lock.
func requestPreparation(config *samplerconfig.Model, session *sessionstore.Session, attribution protocol.SessionAttribution, compaction bool, budgets samplersettings.ToolBudgets) *providerrequest.Preparation {
	return &providerrequest.Preparation{
		ToolBudgets: budgets, Model: config, SessionEffort: session.Effort, SessionConfiguration: append([]byte(nil), session.Configuration...),
		Attribution: attribution, Compaction: compaction,
	}
}

func (a responsesAdapter) sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*responses.Response, *sampleResult, error) {
	authorization, headers, err := providerAuthorization(connection, attribution)
	if err != nil {
		return nil, nil, err
	}
	response, err := responses.Sample(ctx, client, connection.GetBaseUrl(), authorization, wire, samplersettings.Dialect(a.config), evidence, headers, compaction, hooks)
	if err != nil {
		return nil, nil, err
	}
	result, err := responsesResult(response)
	return response, result, err
}

// sampleSocket makes one sampling call on a Responses WebSocket.
func (a responsesAdapter) sampleSocket(ctx context.Context, socket *responses.Socket, wire []byte, evidence protocol.EvidenceSink, hooks protocol.ProviderHooks) (*sampleResult, error) {
	response, err := socket.Sample(ctx, wire, samplersettings.Dialect(a.config), evidence, hooks)
	if err != nil {
		return nil, err
	}
	return responsesResult(response)
}

func responsesResult(response *responses.Response) (*sampleResult, error) {
	records := make([]json.RawMessage, 0, len(response.Output))
	for _, item := range response.Output {
		record, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	audit, err := response.Audit()
	if err != nil {
		return nil, err
	}
	return &sampleResult{
		Records: records, Audit: &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Responses{Responses: audit}},
		ContextTokens: response.Terminal.TotalTokens(), ResponseID: response.Terminal.ID(),
	}, nil
}

func (a responsesAdapter) Sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
	_, result, err := a.sample(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
	return result, err
}

func anthropicAuthorization(connection *samplerconfig.Connection, attribution providerAttribution) (map[string]string, error) {
	switch samplersettings.AuthType(connection.GetAuth()) {
	case samplersettings.AuthTypeAnthropicAPIKey:
		credential, err := readProviderCredential(connection)
		if err != nil {
			return nil, err
		}
		return map[string]string{"x-api-key": credential}, nil
	case samplersettings.AuthTypeAgentplaneIngress:
		authorization, headers, err := providerAuthorization(connection, attribution)
		if err != nil {
			return nil, err
		}
		if authorization != "" {
			headers["authorization"] = authorization
		}
		return headers, nil
	default:
		return nil, protocol.ErrInvalid
	}
}

func (a anthropicAdapter) sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*anthropic.Response, *sampleResult, error) {
	headers, err := anthropicAuthorization(connection, attribution)
	if err != nil {
		return nil, nil, err
	}
	response, err := anthropic.Sample(ctx, client, connection.GetBaseUrl(), a.config.GetAnthropicMessages(), wire, evidence, headers, compaction, hooks)
	if err != nil {
		return nil, nil, err
	}
	audit, err := response.Audit()
	if err != nil {
		return nil, nil, err
	}
	return response, &sampleResult{
		Records: []json.RawMessage{response.Message}, Audit: &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Anthropic{Anthropic: audit}},
		ContextTokens: response.ContextTokens, ResponseID: response.ID(),
	}, nil
}

func (a anthropicAdapter) Sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
	_, result, err := a.sample(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
	return result, err
}

func readProviderCredential(connection *samplerconfig.Connection) (string, error) {
	credential, err := samplersettings.ReadCredential(connection.GetAuth())
	if err != nil {
		return "", &protocol.KnownFailureError{Message: "The provider credential for this model route is unavailable.", Evidence: &intentrecord.Failure{Reason: "provider credential unavailable", Error: err.Error(), Dispatched: new(false)}}
	}
	return credential, nil
}

func (a responsesAdapter) CanAutoCompact(protocol.Context) bool { return true }

func (a anthropicAdapter) CanAutoCompact(protocol.Context) bool { return true }

func (a responsesAdapter) PrepareCompaction(c *sessionstore.Conversation, s *sessionstore.Session, attribution protocol.SessionAttribution, budgets samplersettings.ToolBudgets) (*compactionPlan, error) {
	original := c.Context().(*responses.Context)
	var response *responses.Response
	var result *sampleResult
	return &compactionPlan{
		Preparation: requestPreparation(a.config, s, attribution, true, budgets),
		Sampler: samplerFunc(func(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
			var err error
			response, result, err = a.sample(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
			return result, err
		}),
		Apply: func(intentID string) (protocol.Context, error) {
			audit, err := response.Audit()
			if err != nil {
				return nil, err
			}
			return responses.ValidateCompaction(original, result.Records, audit, response.Events, intentID)
		},
	}, nil
}

// The Store fills the request's cache-diagnostics previous message ID under the conversation lock.
func (a anthropicAdapter) PrepareCompaction(c *sessionstore.Conversation, s *sessionstore.Session, attribution protocol.SessionAttribution, budgets samplersettings.ToolBudgets) (*compactionPlan, error) {
	preparation := requestPreparation(a.config, s, attribution, true, budgets)
	params, err := providerrequest.AnthropicParams(*preparation, c.Instructions)
	if err != nil {
		return nil, err
	}
	params.Context = c.Context().(*anthropic.Context)
	plan, err := anthropic.PrepareCompaction(params, a.config.GetAnthropicMessages(), "", samplersettings.ProviderEffort(a.config, s.Effort))
	if err != nil {
		return nil, err
	}
	preparation.PreparedCompaction = providerrequest.AnthropicCompaction(plan.Body)
	var response *anthropic.Response
	var result *sampleResult
	return &compactionPlan{
		Preparation: preparation,
		Sampler: samplerFunc(func(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
			var err error
			response, result, err = a.sample(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
			return result, err
		}),
		Apply: func(intentID string) (protocol.Context, error) {
			audit, err := response.Audit()
			if err != nil {
				return nil, err
			}
			return plan.Apply(result.Records, audit, response.Events, intentID)
		},
	}, nil
}

func (a chatAdapter) sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*chatcompletions.Result, *sampleResult, error) {
	authorization, headers, err := providerAuthorization(connection, attribution)
	if err != nil {
		return nil, nil, err
	}
	response, err := chatcompletions.Sample(ctx, client, connection.GetBaseUrl(), authorization, wire, evidence, headers, compaction, hooks)
	if err != nil {
		return nil, nil, err
	}
	audit := &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_ChatCompletions{ChatCompletions: response.Audit.Proto()}}
	return response, &sampleResult{Records: []json.RawMessage{response.Record}, Audit: audit, ContextTokens: response.ContextTokens}, nil
}

func (a chatAdapter) Sample(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
	_, result, err := a.sample(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
	return result, err
}

func (a chatAdapter) CanAutoCompact(state protocol.Context) bool {
	return state.(*chatcompletions.Context).CanCompact(int(a.config.GetChatCompaction().GetKeepRecentTokens()))
}

func (a chatAdapter) PrepareCompaction(c *sessionstore.Conversation, session *sessionstore.Session, attribution protocol.SessionAttribution, budgets samplersettings.ToolBudgets) (*compactionPlan, error) {
	config := a.config.GetChatCompaction()
	if config == nil {
		return nil, protocol.ErrPrecondition
	}
	plan, err := c.Context().(*chatcompletions.Context).PrepareCompaction(config)
	if err != nil {
		return nil, err
	}
	var response *chatcompletions.Result
	return &compactionPlan{
		Preparation: requestPreparation(a.config, session, attribution, true, budgets),
		Sampler: samplerFunc(func(ctx context.Context, client *http.Client, connection *samplerconfig.Connection, wire []byte, evidence protocol.EvidenceSink, attribution providerAttribution, compaction bool, hooks protocol.ProviderHooks) (*sampleResult, error) {
			var result *sampleResult
			var err error
			response, result, err = a.sample(ctx, client, connection, wire, evidence, attribution, compaction, hooks)
			return result, err
		}),
		Apply: func(intentID string) (protocol.Context, error) {
			return plan.Apply([]json.RawMessage{response.Record}, response.Audit, intentID)
		},
		ValidateReplacement: func(replacement protocol.Context) error {
			return plan.CheckReduction(replacement.(*chatcompletions.Context))
		},
	}, nil
}
