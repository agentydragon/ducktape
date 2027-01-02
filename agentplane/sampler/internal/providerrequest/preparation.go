package providerrequest

import (
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// Snapshot contains only values read under the conversation lock. No mutable
// conversation, native context, projection cache or transaction escapes to the builder.
type Snapshot struct {
	API               protocol.APIStyle
	Instructions      *string
	PreviousProfileID content.ContentID
	PreviousFirstID   content.ContentID
	Continuation      Continuation
}

// Continuation is the immutable value a native API reads from the locked native context for its
// builder (Native.Continuation), or nil when the API needs none.
type Continuation interface{ continuation() }

type anthropicContinuation struct{ previousID string }

func (anthropicContinuation) continuation() {}

// PreparedCompaction is a compaction request body that a native API builds before the Store takes
// its locks, or nil when the API builds compaction requests under the lock.
type PreparedCompaction interface{ preparedCompaction() }

type anthropicCompaction struct{ body anthropic.Request }

func (anthropicCompaction) preparedCompaction() {}

// AnthropicCompaction carries a prepared Anthropic compaction body to the Store.
func AnthropicCompaction(body anthropic.Request) PreparedCompaction {
	return anthropicCompaction{body: body}
}

type ProjectionKey string

const (
	anthropicProjectionKey     ProjectionKey = "anthropic_messages/v1"
	chatProjectionKey          ProjectionKey = "chat_completions/v1"
	responsesProjectionVersion ProjectionKey = "responses/v1/"
)

// History is either an incremental projection of the locked native context or
// a complete compaction context. Store resolves and persists it before dispatch.
type (
	History    interface{ requestHistory() }
	Projection struct{ Key ProjectionKey }
	Complete   struct{ IDs []content.ContentID }
)

func (Projection) requestHistory() {}
func (Complete) requestHistory()   {}

type Recipe struct {
	ProfileID content.ContentID
	PrefixIDs []content.ContentID
	SuffixIDs []content.ContentID
	History   History
}

// Preparation is the immutable input needed to prepare a native request after the
// Store has acquired its transaction locks and checked the current owner, interrupt, and pending
// intent state. Snapshot carries the locked values used by native assembly. The Session fields are
// filled for every API; each native builder reads the ones its request uses.
type Preparation struct {
	ToolBudgets          samplersettings.ToolBudgets
	Model                *samplerconfig.Model
	SessionEffort        string
	SessionConfiguration []byte
	Attribution          protocol.SessionAttribution
	Compaction           bool
	PreparedCompaction   PreparedCompaction
}

func (p Preparation) modelSurface() (protocol.ToolSurface, error) {
	var launch sessionconfig.Configuration
	if err := proto.Unmarshal(p.SessionConfiguration, &launch); err != nil {
		return protocol.ToolSurface{}, err
	}
	return toolcontract.ModelSurface(samplersettings.ExecEncoding(p.Model), p.ToolBudgets, launch.GetPerCommandEnvironment())
}

// AnthropicParams selects the same effort and tool surface for sampling and compaction.
// Per-message effort starts from the launch configuration and tracks later changes in messages.
func AnthropicParams(p Preparation, instructions *string) (anthropic.RequestParams, error) {
	config := p.Model.GetAnthropicMessages()
	if config == nil {
		return anthropic.RequestParams{}, protocol.ErrInvalid
	}
	effort := p.SessionEffort
	if config.GetPerMessageEffort() {
		launch := &sessionconfig.Configuration{}
		if err := proto.Unmarshal(p.SessionConfiguration, launch); err != nil {
			return anthropic.RequestParams{}, err
		}
		effort = launch.GetSpec().GetReasoningEffort()
	}
	tools, err := p.modelSurface()
	if err != nil {
		return anthropic.RequestParams{}, err
	}
	return anthropic.RequestParams{Model: p.Model.GetProviderModel(), Effort: effort, Instructions: instructions, Tools: tools}, nil
}

func Prepare(store content.ReadWriter, snapshot Snapshot, preparation Preparation) (Recipe, error) {
	if snapshot.API != samplersettings.API(preparation.Model) {
		return Recipe{}, protocol.ErrInvalid
	}
	native, err := For(snapshot.API)
	if err != nil {
		return Recipe{}, err
	}
	return native.prepare(store, snapshot, preparation)
}

func (chatNative) prepare(store content.ReadWriter, snapshot Snapshot, p Preparation) (Recipe, error) {
	profile, system := snapshot.PreviousProfileID, snapshot.PreviousFirstID
	sampling := chatcompletions.SamplingFromConfig(p.Model.GetChatSampling())
	if profile == "" {
		tools, err := p.modelSurface()
		if err != nil {
			return Recipe{}, err
		}
		profile, system, err = chatcompletions.PrepareRequest(store, p.Model.GetProviderModel(), p.SessionEffort, sampling, snapshot.Instructions, tools)
		if err != nil {
			return Recipe{}, err
		}
	} else {
		var err error
		profile, err = chatcompletions.PrepareNextProfile(store, profile, p.Model.GetProviderModel(), p.SessionEffort, sampling)
		if err != nil {
			return Recipe{}, err
		}
	}
	if system == "" {
		return Recipe{}, protocol.ErrInvalid
	}
	recipe := Recipe{ProfileID: profile, PrefixIDs: []content.ContentID{system}, History: Projection{Key: ProjectionFor(p.Model)}}
	if p.Compaction {
		if p.Model.GetChatCompaction() == nil {
			return Recipe{}, protocol.ErrPrecondition
		}
		profile, instruction, err := chatcompletions.PrepareCompactionRequest(store, profile, p.Model.GetChatCompaction())
		if err != nil {
			return Recipe{}, err
		}
		recipe.ProfileID = profile
		recipe.SuffixIDs = []content.ContentID{instruction}
	}
	return recipe, nil
}

func (responsesNative) prepare(store content.ReadWriter, snapshot Snapshot, p Preparation) (Recipe, error) {
	tools, err := p.modelSurface()
	if err != nil {
		return Recipe{}, err
	}
	params := responses.RequestParams{
		Model: p.Model.GetProviderModel(), Effort: p.SessionEffort,
		Attribution: p.Attribution, Instructions: snapshot.Instructions, Tools: tools,
		Store: p.Model.GetResponses().GetStore(),
	}
	var body responses.Request
	if p.Compaction {
		body, err = responses.BuildCompactionRequest(params, samplersettings.Dialect(p.Model), samplersettings.ExecEncoding(p.Model))
	} else {
		body, err = responses.BuildRequest(params, samplersettings.Dialect(p.Model), samplersettings.ExecEncoding(p.Model))
	}
	if err != nil {
		return Recipe{}, err
	}
	if snapshot.PreviousProfileID != "" {
		body, err = responses.FreezeRequest(store, snapshot.PreviousProfileID, body)
		if err != nil {
			return Recipe{}, err
		}
		if snapshot.PreviousFirstID != "" {
			body, err = responses.FreezeToolDeclaration(store, snapshot.PreviousFirstID, body)
			if err != nil {
				return Recipe{}, err
			}
		}
	}

	profile, ids, err := responses.StoreRequest(store, body)
	if err != nil {
		return Recipe{}, err
	}
	recipe := Recipe{ProfileID: profile, PrefixIDs: ids, History: Projection{Key: ProjectionFor(p.Model)}}
	if p.Compaction {
		// BuildCompactionRequest appends a trigger that follows the projected history.
		if len(ids) == 0 {
			return Recipe{}, protocol.ErrInvalid
		}
		last := len(ids) - 1
		recipe.PrefixIDs, recipe.SuffixIDs = ids[:last:last], ids[last:]
	}
	return recipe, nil
}

func (anthropicNative) prepare(store content.ReadWriter, snapshot Snapshot, p Preparation) (Recipe, error) {
	var body anthropic.Request
	var err error
	continuation, ok := snapshot.Continuation.(anthropicContinuation)
	if !ok && snapshot.Continuation != nil {
		return Recipe{}, protocol.ErrInvalid
	}
	if p.Compaction {
		prepared, ok := p.PreparedCompaction.(anthropicCompaction)
		if !ok {
			return Recipe{}, protocol.ErrInvalid
		}
		body = prepared.body
		// The runtime builds the body before the lock; the previous message ID is read under it.
		if body.Diagnostics != nil && continuation.previousID != "" {
			previous := continuation.previousID
			body.Diagnostics = &anthropic.Diagnostics{PreviousMessageID: &previous}
		}
	} else {
		params, err := AnthropicParams(p, snapshot.Instructions)
		if err != nil {
			return Recipe{}, err
		}
		body, err = anthropic.BuildRequest(params, p.Model.GetAnthropicMessages(), continuation.previousID)
		if err != nil {
			return Recipe{}, err
		}

		// Sampling projects history from the locked context. Compaction supplies its own messages.
		body.Messages = nil
	}
	if snapshot.PreviousProfileID != "" {
		body, err = anthropic.FreezeRequest(store, snapshot.PreviousProfileID, body)
		if err != nil {
			return Recipe{}, err
		}
	}

	profile, ids, err := anthropic.StoreRequest(store, body)
	if err != nil {
		return Recipe{}, err
	}
	recipe := Recipe{ProfileID: profile, History: Projection{Key: ProjectionFor(p.Model)}}
	if p.Compaction {
		recipe.History = Complete{IDs: ids}
	}
	return recipe, nil
}

// ProjectionFor is the history projection key of the model's route, or "" for a model whose API
// settings validation would reject.
func ProjectionFor(config *samplerconfig.Model) ProjectionKey {
	native, err := For(samplersettings.API(config))
	if err != nil {
		return ""
	}
	return native.ProjectionKey(config)
}
