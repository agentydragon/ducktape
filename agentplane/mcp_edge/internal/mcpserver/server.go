// Package mcpserver serves the standalone edge's /mcp endpoint to callers on an external Connection: the Action
// tools and the caller's direct tools, including workflow guides, over stateless Streamable HTTP. It reaches the Action
// Service only through its workload API.
package mcpserver

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
)

// toolsJSON is the tool definitions: names, descriptions, input schemas and annotations.
// The Go MCP contract tests hold the listed generic tools to this file.
//
//go:embed tools.json
var toolsJSON []byte

type toolDefinition struct {
	Name        string               `json:"name"`
	Title       string               `json:"title"`
	Description string               `json:"description"`
	InputSchema json.RawMessage      `json:"inputSchema"`
	Annotations *mcp.ToolAnnotations `json:"annotations"`
}

// Options configures the /mcp handler.
type Options struct {
	Reflected   *directtools.Hosts
	ToolContext func(context.Context) (context.Context, error)
	// ToolListTimeout bounds tools/list's wait for the Action Service's group list.
	ToolListTimeout time.Duration
	// MaxWaitSeconds bounds wait.wait_seconds.
	MaxWaitSeconds float64
	// DirectWaitSeconds is how long a direct tool call waits for its Action to finish before answering with the
	// request to wait on; at most MaxWaitSeconds, which the settings validation enforces.
	DirectWaitSeconds float64
	// ResourceMetadataURL is the protected resource metadata a refused request's challenge names; empty names none.
	ResourceMetadataURL string
	Logger              *slog.Logger
}

// NewHandler serves /mcp. A request needs a bearer the verifier accepts; Action tools call core with that request's
// context, which carries the verified auth.TokenInfo, and attach no credential of their own. Guide reads use the shared documentation service. Cross-origin browser requests are refused, and go-sdk's DNS-rebinding protection guards a loopback listener.
func NewHandler(core pb.ActionServiceClient, verifier auth.TokenVerifier, options Options) http.Handler {
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	t := &tools{
		core:              core,
		logger:            options.Logger,
		maxWaitSeconds:    options.MaxWaitSeconds,
		directWaitSeconds: options.DirectWaitSeconds,
	}
	schemaCache := mcp.NewSchemaCache()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Stateless HTTP creates a fresh SDK server for each request. Snapshot the catalog with this authenticated
		// request's context; the SDK's name-based cursor can continue on a later request without a server-side session.
		var catalog *pb.ListActionGroupsResponse
		if options.Reflected == nil {
			var err error
			catalog, err = core.ListActionGroups(r.Context(), &pb.ListActionGroupsRequest{})
			if err != nil {
				options.Logger.WarnContext(r.Context(), "listing direct MCP tools failed; serving generic tools only", "error", err)
				catalog = nil
			}
		}
		server, err := newServer(t, options, schemaCache, catalog)
		if err != nil {
			options.Logger.ErrorContext(r.Context(), "registering direct MCP tools failed", "error", err)
			w.Header().Set("Retry-After", "60")
			http.Error(w, "MCP tool metadata is temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
			Stateless: true,
			Logger:    options.Logger,
		})
		transport.ServeHTTP(w, r)
	})
	return http.NewCrossOriginProtection().Handler(
		requireCaller(verifier, options.ResourceMetadataURL, options.Logger, withTransportContext(handler)),
	)
}

const serverInstructions = "Call docs__GetGuide for workflow help. Discover Actions with actions__ListActionGroups and read an individual schema with actions__GetAction. " +
	"Submit each operation once with actions__SubmitActionRequest and keep its idempotency key. Follow the action_request.id with wait_for_action; after a lost submission reply, pass the original idempotency_key instead. " +
	"Use actions__GetActionPolicy for live policy, actions__ListActionRequestEvents for progress, and actions__CancelActionRequest to withdraw an undispatched request. Check the receipt state and the Action result before starting dependent work."

func newServer(t *tools, options Options, schemaCache *mcp.SchemaCache, catalog *pb.ListActionGroupsResponse) (*mcp.Server, error) {
	server := mcp.NewServer(&mcp.Implementation{Name: "Agentplane Actions"}, &mcp.ServerOptions{
		Instructions: serverInstructions,
		Logger:       options.Logger,
		SchemaCache:  schemaCache,
	})
	server.AddReceivingMiddleware(t.advertiseCompatibleSchemas)
	var definitions []toolDefinition
	if err := json.Unmarshal(toolsJSON, &definitions); err != nil {
		panic(fmt.Sprintf("mcpserver: tools.json: %v", err))
	}
	known := map[string]toolDefinition{}
	for _, definition := range definitions {
		known[definition.Name] = definition
	}
	logger := options.Logger
	t.addWaitForAction(server)
	addTool(server, known["list_actions"], logger, func(ctx context.Context, input listActionsInput) (*mcp.CallToolResult, error) {
		// Reuse this request's snapshot. If tool registration couldn't fetch it, let the generic tool retry.
		groups := catalog
		if groups == nil {
			var err error
			groups, err = t.core.ListActionGroups(ctx, &pb.ListActionGroupsRequest{})
			if err != nil {
				return nil, err
			}
		}
		return listActions(groups, input)
	})
	addTool(server, known["get_action_group"], logger, t.getActionGroup)
	addTool(server, known["get_action"], logger, t.getAction)
	addTool(server, known["list_execution_profiles"], logger, t.listExecutionProfiles)
	addTool(server, known["get_execution_profile"], logger, t.getExecutionProfile)
	addTool(server, known["request_action"], logger, t.requestAction)
	addTool(server, known["get_action_request"], logger, t.getActionRequest)
	addTool(server, known["get_action_result"], logger, t.getActionResult)
	if options.Reflected != nil {
		return server, t.registerReflected(server, options)
	}
	direct, err := t.registerDirectTools(server, catalog, logger, nil)
	if err != nil {
		return nil, err
	}
	server.AddReceivingMiddleware(t.directTools(logger, direct))
	return server, nil
}

// advertiseCompatibleSchemas removes the root composition keywords that Claude rejects in
// tool definitions. The registered schemas and server-side argument validation are unchanged.
func (t *tools) advertiseCompatibleSchemas(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, request)
		list, ok := result.(*mcp.ListToolsResult)
		if err != nil || !ok || list == nil {
			return result, err
		}
		for i, tool := range list.Tools {
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				return nil, fmt.Errorf("encode input schema of %q: %w", tool.Name, err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, fmt.Errorf("read input schema of %q: %w", tool.Name, err)
			}
			count := len(fields)
			hidesProperties := false
			for _, keyword := range compositionKeywords {
				hidesProperties = hidesProperties || branchesDeclareProperties(fields[keyword])
				delete(fields, keyword)
			}
			if len(fields) != count {
				if hidesProperties {
					t.logger.WarnContext(ctx, "root schema composition hid properties from the advertised tool schema", "tool", tool.Name)
				}
				listed := *tool
				listed.InputSchema = fields
				list.Tools[i] = &listed
			}
		}
		return result, nil
	}
}

var compositionKeywords = [...]string{"oneOf", "anyOf", "allOf"}

// Follow composition branches, not constraints such as required or not.
func branchesDeclareProperties(raw json.RawMessage) bool {
	var branches []json.RawMessage
	if json.Unmarshal(raw, &branches) != nil {
		return false
	}
	for _, raw := range branches {
		var branch map[string]json.RawMessage
		if json.Unmarshal(raw, &branch) != nil {
			continue // JSON Schema also permits boolean branches.
		}
		var properties map[string]json.RawMessage
		if json.Unmarshal(branch["properties"], &properties) == nil && len(properties) != 0 {
			return true
		}
		for _, keyword := range compositionKeywords {
			if branchesDeclareProperties(branch[keyword]) {
				return true
			}
		}
	}
	return false
}

// addTool registers one tool. The tool runs on a context a disconnect does not cancel, so a call that changes state
// finishes: only a wait ends with its caller.
func addTool[In any](server *mcp.Server, definition toolDefinition, logger *slog.Logger,
	handle func(context.Context, In) (*mcp.CallToolResult, error),
) {
	tool := &mcp.Tool{
		Name:        definition.Name,
		Title:       definition.Title,
		Description: definition.Description,
		InputSchema: definition.InputSchema,
		Annotations: definition.Annotations,
	}
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, any, error) {
		result, err := handle(context.WithoutCancel(ctx), input)
		if err != nil {
			return nil, nil, toolFailure(ctx, logger, definition.Name, err)
		}
		return result, nil, nil
	})
}

// toolFailure is what the caller reads of a failed tool call: a toolError as written, and any other failure masked
// after it is logged.
func toolFailure(ctx context.Context, logger *slog.Logger, tool string, err error) error {
	var refusal toolError
	switch {
	case errors.As(err, &refusal):
		return refusal
	case errors.Is(err, errDisconnected):
		logger.InfoContext(ctx, "caller disconnected during a wait", "tool", tool)
	default:
		logger.ErrorContext(ctx, "tool call failed", "tool", tool, "error", err)
	}
	return maskedError(tool)
}
