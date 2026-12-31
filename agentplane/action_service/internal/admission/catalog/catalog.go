// Package catalog is the Action Service's reviewed ActionGroups: the `action_groups` setting, each group bound to the
// executor its Actions run on, with the Actions it offers. The same lookup routes an Execution to its executor.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/argumentschema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

// keyPattern is what a group key and other stable identifiers match: a lowercase identifier.
var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// actionNamePattern also admits mixed-case RPC method names while keeping the existing ASCII identifier shape.
var actionNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

const maxKeyLength = 200

// ActionDefinition is one Action's description and parameter contract.
type ActionDefinition struct {
	Description           string
	PresentationContract  string
	PresentationBindingID string
	// InputSchema is the JSON Schema a submission's arguments are validated against: a JSON object.
	InputSchema json.RawMessage
	// InputSchemaValidation is the established status of the tool-schema check; nil means unknown.
	InputSchemaValidation *action_servicepb.InputSchemaValidation
	// Arguments is InputSchema compiled once, shared by every check of this Action.
	Arguments *argumentschema.Schema
	// RPCMethod pins the reflected target independently of the stored Action identity.
	RPCMethod string
	// ValidateRPC checks the reflected wire type and rules JSON Schema cannot express.
	ValidateRPC func(json.RawMessage) error
	// Title is the Action's display name; nil when it has none.
	Title *string
	// Annotations are the MCP tool's behavior hints; nil when it gives none. They shape how a client presents the
	// Action as a direct tool, never what the service allows.
	Annotations *ToolAnnotations
	// AllowedProfiles is nil for an unprofiled Action. A non-nil list is explicit and non-empty.
	AllowedProfiles []string
}

// ToolAnnotations are an MCP tool's behavior hints. Each is nil where the tool does not give it.
type ToolAnnotations struct {
	Title           *string
	ReadOnlyHint    *bool
	DestructiveHint *bool
	IdempotentHint  *bool
	OpenWorldHint   *bool
}

// Binding is where a group's Actions run: an MCPBinding, a PodBinding or a ServiceBinding.
type Binding interface{ isBinding() }

// MCPBinding reaches a reviewed upstream MCP server.
type MCPBinding struct {
	// Description is the executor as a caller sees it, such as whose account it acts as.
	Description           string
	Config                MCPConfig
	PresentationBindingID string
	PresentationContracts map[string]string
}

// MCPConfig carries the backend settings from the catalog to the executor. No caller sees them.
type MCPConfig struct {
	Typed *actionconfig.McpExecutorConfig
	// CLEANUP(added 2026-12-31): Remove Legacy with Executor.config once the staging settings and rollback image use mcp_config.
	Legacy json.RawMessage
}

// WithPresentation attaches only the contract reviewed for this tool on the binding.
func (b MCPBinding) WithPresentation(name string, definition ActionDefinition) ActionDefinition {
	if contract := b.PresentationContracts[name]; contract != "" {
		definition.PresentationContract = contract
		definition.PresentationBindingID = b.PresentationBindingID
	}
	return definition
}

// PodBinding runs the sandbox Actions in this service, as their caller, in boxes stamped from PodTemplates.
type PodBinding struct {
	// Description is the executor as a caller sees it.
	Description string
	// Namespace is where boxes run and are exec'd.
	Namespace string
	// Templates are the boxes a caller may create: each names a PodTemplate in Namespace and says what a box made
	// from it holds, for the caller choosing one.
	Templates         map[string]string
	MaxTimeoutSeconds int
	MaxOutputBytes    int
}

// ServiceBinding is a GRPC or HISTORY_WAIT group's executor.
type ServiceBinding struct {
	Kind        action_servicepb.ExecutorKind
	Description string
	// Endpoint is the grpc_endpoints key the group's calls go to.
	Endpoint string
	// Service is a GRPC group's service on Endpoint.
	Service protoreflect.FullName
}

func (MCPBinding) isBinding()     {}
func (PodBinding) isBinding()     {}
func (ServiceBinding) isBinding() {}

// Group is the unit of discovery and ownership: one executor binding, many Actions.
type Group struct {
	Title       string
	Description string
	Executor    Binding
	// Available is whether the group is offered now.
	Available bool
	Actions   map[string]ActionDefinition
	// Discover returns offered Actions with names and profile allowlists already resolved.
	Discover func(context.Context) (map[string]ActionDefinition, error)
	// ObservedActions is the last discovery published for open watches. Nil means
	// unavailable. New requests still call Discover, including after failures.
	ObservedActions map[string]ActionDefinition
	// CallerProfileID delegates a live Identity. ServiceProfileID calls with service authority.
	CallerProfileID  string
	ServiceProfileID string
	// HiddenActions remain executable for already-admitted requests but are not discoverable or newly submittable.
	HiddenActions map[string]struct{}
	// DirectTools are the Actions a Connection also sees as MCP tools of its own, named
	// `<group>__<action>`; nil when the group offers none.
	DirectTools map[string]*string
	// Health is this replica's view of an MCP group's connection, as its executor reports it; nil for a group without
	// one.
	Health *action_servicepb.McpHealth
}

// Current resolves reflected Actions without changing the shared configuration.
func (g *Group) Current(ctx context.Context) *Group {
	if !g.Available || g.Discover == nil {
		return g
	}
	snapshot := *g
	var err error
	snapshot.Actions, err = g.Discover(ctx)
	snapshot.Available = err == nil
	if err != nil {
		snapshot.Actions = nil
	}
	snapshot.ResolveDirectTools()
	return &snapshot
}

// Reflected reports whether agents invoke this group directly under their
// own identity. The history_wait executor still offers a durable caller path.
func (g *Group) Reflected() bool {
	binding, ok := g.Executor.(ServiceBinding)
	return ok && binding.Kind == action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC
}

// ResolveDirectTools updates a private snapshot, never the shared group.
func (g *Group) ResolveDirectTools() {
	if g.Reflected() {
		g.DirectTools = nil
		return
	}
	if g.CallerProfileID == "" {
		return
	}
	g.DirectTools = make(map[string]*string)
	for name, def := range g.Actions {
		if _, hidden := g.HiddenActions[name]; !hidden && slices.Contains(def.AllowedProfiles, g.CallerProfileID) {
			g.DirectTools[name] = &g.CallerProfileID
		}
	}
}

// Catalog is the groups this process was started with, by key. The zero Catalog holds none.
//
// While the catalog serves, a group changes only through Update, which replaces it: a group read from the catalog
// never changes under its reader.
type Catalog struct {
	// mu guards which group each key holds, and changed.
	mu       sync.RWMutex
	groups   map[string]*Group
	profiles map[string]*action_servicepb.ExecutionProfile
	// changed is closed by the next Update; nil in the zero Catalog, which never changes.
	changed chan struct{}
}

// Groups are the catalog's groups in key order, as they stood when the iteration began.
func (c *Catalog) Groups() iter.Seq2[string, *Group] {
	return func(yield func(string, *Group) bool) {
		c.mu.RLock()
		keys := slices.Sorted(maps.Keys(c.groups))
		groups := make([]*Group, len(keys))
		for i, key := range keys {
			groups[i] = c.groups[key]
		}
		c.mu.RUnlock()
		for i, key := range keys {
			if !yield(key, groups[i]) {
				return
			}
		}
	}
}

// Group reads one configured ActionGroup without applying its current availability.
func (c *Catalog) Group(key string) (*Group, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	group, found := c.groups[key]
	return group, found
}

// Changed is closed by the next Update. A reader takes it before it reads the groups, so that a change made while it
// reads still wakes it.
func (c *Catalog) Changed() <-chan struct{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.changed
}

// Profiles are copies of the configured execution profiles in stable ID order.
func (c *Catalog) Profiles() iter.Seq2[string, *action_servicepb.ExecutionProfile] {
	return func(yield func(string, *action_servicepb.ExecutionProfile) bool) {
		for _, id := range slices.Sorted(maps.Keys(c.profiles)) {
			if !yield(id, proto.CloneOf(c.profiles[id])) {
				return
			}
		}
	}
}

// Profile reads a copy of one configured profile by ID.
func (c *Catalog) Profile(id string) (*action_servicepb.ExecutionProfile, bool) {
	profile, found := c.profiles[id]
	return proto.CloneOf(profile), found
}

// Update changes the group under key while the catalog serves, as the group's executor learns its backend's Actions
// and health, and wakes the readers waiting on Changed. change gets a copy of the group, must not read the catalog,
// and replaces the Actions or health it changes rather than modifying them, as a reader may still hold the group as
// it was. A key the catalog does not hold panics: an executor serves one of the catalog's groups.
func (c *Catalog) Update(key string, change func(*Group)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	current, held := c.groups[key]
	if !held {
		panic(fmt.Sprintf("catalog: no ActionGroup %q to update", key))
	}
	next := *current
	change(&next)
	c.groups[key] = &next
	close(c.changed)
	c.changed = make(chan struct{})
}

var (
	// ErrUnknownAction is an Action the catalog does not hold.
	ErrUnknownAction = errors.New("unknown Action")
	// ErrUnavailable is an Action of a group that is not offered now.
	ErrUnavailable = errors.New("ActionGroup is temporarily unavailable")
)

// Resolve returns the Action and its group. An unavailable group's Actions are ErrUnavailable whether or not it
// lists them, as it lists none while it is unavailable.
func (c *Catalog) Resolve(ctx context.Context, group, action string) (*Group, ActionDefinition, error) {
	g, _ := c.Group(group)
	if g != nil {
		g = g.Current(ctx)
	}
	return resolve(g, group, action, false)
}

// ResolveForExecution also resolves hidden historical Actions so requests admitted before a migration keep their
// original executor route. Submit and discovery must use Resolve.
func (c *Catalog) ResolveForExecution(group, action string) (*Group, ActionDefinition, error) {
	g, _ := c.Group(group)
	return resolve(g, group, action, true)
}

func resolve(g *Group, group, action string, includeHidden bool) (*Group, ActionDefinition, error) {
	known := g != nil
	if known && !g.Available {
		return nil, ActionDefinition{}, ErrUnavailable
	}
	var definition ActionDefinition
	if known {
		definition, known = g.Actions[action]
		if _, hidden := g.HiddenActions[action]; hidden && !includeHidden {
			known = false
		}
	}
	if !known {
		return nil, ActionDefinition{}, fmt.Errorf("%w %s/%s", ErrUnknownAction, group, action)
	}
	return g, definition, nil
}

// New builds the catalog the `action_groups` and `execution_profiles` settings describe. protovalidate has checked
// them against config.proto first; New adds what the schema can't state.
//
// Its errors name keys and fields, never a value: an MCP server's configuration can hold a credential.
func New(groups map[string]*actionconfig.ActionGroup, profiles map[string]*actionconfig.ExecutionProfile) (*Catalog, error) {
	c := &Catalog{
		groups: make(map[string]*Group, len(groups)), profiles: make(map[string]*action_servicepb.ExecutionProfile, len(profiles)),
		changed: make(chan struct{}),
	}
	for id, profile := range profiles {
		if profile.GetAllowNamedIdentity() && profile.GetExecutionMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY {
			return nil, fmt.Errorf("profile %s: allow_named_identity requires caller identity mode", id)
		}
		c.profiles[id] = &action_servicepb.ExecutionProfile{
			Id: id, Mode: profile.GetExecutionMode(), Description: profile.GetDescription(), AllowNamedIdentity: profile.GetAllowNamedIdentity(),
		}
	}
	presentationBindings := make(map[string]string)
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		group, err := newGroup(key, groups[key])
		if err != nil {
			return nil, fmt.Errorf("group %s: %w", key, err)
		}
		if group.CallerProfileID != "" || group.ServiceProfileID != "" {
			if _, ok := group.Executor.(ServiceBinding); !ok || len(group.DirectTools) != 0 {
				return nil, fmt.Errorf("group %s: execution profiles require a service executor and no explicit direct_tools", key)
			}
			if id := group.CallerProfileID; id != "" && c.profiles[id].GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY {
				return nil, fmt.Errorf("group %s: invalid caller profile", key)
			}
			if id := group.CallerProfileID; group.Reflected() && id != "" && !c.profiles[id].GetAllowNamedIdentity() {
				return nil, fmt.Errorf("group %s: a reflected caller profile must allow named Identities", key)
			}
			if id := group.ServiceProfileID; id != "" && c.profiles[id].GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE {
				return nil, fmt.Errorf("group %s: invalid service profile", key)
			}
		}
		if mcp, ok := group.Executor.(MCPBinding); ok && mcp.PresentationBindingID != "" {
			if previous, exists := presentationBindings[mcp.PresentationBindingID]; exists {
				return nil, fmt.Errorf("group %s: presentation_binding_id already used by group %s", key, previous)
			}
			presentationBindings[mcp.PresentationBindingID] = key
		}
		c.groups[key] = group
	}
	return c, nil
}

func newGroup(key string, s *actionconfig.ActionGroup) (*Group, error) {
	executor, err := binding(key, s.GetExecutor())
	if err != nil {
		return nil, fmt.Errorf("executor: %w", err)
	}
	g := &Group{
		Title:            s.GetTitle(),
		CallerProfileID:  s.GetCallerProfileId(),
		ServiceProfileID: s.GetServiceProfileId(),
		Description:      s.GetDescription(),
		Executor:         executor,
		Available:        s.GetAvailable(),
		Actions:          make(map[string]ActionDefinition),
		HiddenActions:    make(map[string]struct{}, len(s.GetHiddenActions())),
	}
	for _, name := range s.GetHiddenActions() {
		g.HiddenActions[name] = struct{}{}
	}
	g.DirectTools = make(map[string]*string, len(s.GetDirectTools()))
	for _, tool := range s.GetDirectTools() {
		g.DirectTools[tool] = nil
	}
	return g, nil
}

func binding(key string, s *actionconfig.Executor) (Binding, error) {
	switch s.GetExecutorKind() {
	case action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP:
		config, err := mcpConfig(key, s)
		if err != nil {
			return nil, err
		}
		return MCPBinding{
			Description: s.GetDescription(), Config: config,
			PresentationBindingID: s.GetPresentationBindingId(), PresentationContracts: maps.Clone(s.GetPresentationContracts()),
		}, nil
	case action_servicepb.ExecutorKind_EXECUTOR_KIND_POD:
		return PodBinding{
			Description: s.GetDescription(), Namespace: s.GetNamespace(), Templates: maps.Clone(s.GetTemplates()),
			MaxTimeoutSeconds: int(s.GetMaxTimeout().GetSeconds()), MaxOutputBytes: int(s.GetMaxOutputBytes()),
		}, nil
	case action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY_WAIT, action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC:
		return ServiceBinding{
			Kind: s.GetExecutorKind(), Description: s.GetDescription(),
			Endpoint: s.GetEndpoint(), Service: protoreflect.FullName(s.GetService()),
		}, nil
	default:
		return nil, errors.New("unsupported executor kind")
	}
}

func mcpConfig(key string, s *actionconfig.Executor) (MCPConfig, error) {
	// The operator settings page joins a group to its MCP server's linkage by this key.
	if typed := s.GetMcpConfig(); typed != nil {
		if oauth, set := typed.GetStreamableHttp().GetAuth().(*actionconfig.McpStreamableHttpConfig_OauthServerId); set && oauth.OauthServerId != key {
			return MCPConfig{}, errors.New("mcp_config.streamable_http.oauth_server_id must be the group's key")
		}
		return MCPConfig{Typed: proto.CloneOf(typed)}, nil
	}
	if serverID, set := s.GetConfig().GetFields()["server_id"]; set {
		if _, null := serverID.GetKind().(*structpb.Value_NullValue); !null && serverID.GetStringValue() != key {
			return MCPConfig{}, errors.New("config.server_id must be the group's key")
		}
	}
	legacy, err := jsonObject(s.GetConfig())
	if err != nil {
		return MCPConfig{}, fmt.Errorf("config %w", err)
	}
	return MCPConfig{Legacy: legacy}, nil
}

// ValidateActionNames validates that configured Action names exactly match the executor's offered Actions.
func ValidateActionNames(group *Group, actions map[string]ActionDefinition) error {
	for name := range actions {
		if !IsActionName(name) {
			return fmt.Errorf("executor offered invalid Action name %q", name)
		}
	}

	for name := range group.HiddenActions {
		if _, offered := actions[name]; !offered {
			return fmt.Errorf("hidden_actions names Action %s that this executor does not offer", name)
		}
	}

	for name := range group.DirectTools {
		if _, offered := actions[name]; !offered {
			return fmt.Errorf("direct_tools names Action %s that this executor does not offer", name)
		}
		if _, isHidden := group.HiddenActions[name]; isHidden {
			return fmt.Errorf("direct_tools names hidden Action %s", name)
		}
	}
	return nil
}

// ApplyGroupProfiles validates the roster and assigns the service group's profiles to every Action.
func ApplyGroupProfiles(group *Group, actions map[string]ActionDefinition) (map[string]ActionDefinition, error) {
	if err := ValidateActionNames(group, actions); err != nil {
		return nil, err
	}
	if group.Reflected() && group.ServiceProfileID == "" {
		return nil, fmt.Errorf("reflected RPCs require a service profile")
	}
	if !group.Reflected() && group.CallerProfileID == "" {
		return actions, nil
	}
	for name, definition := range actions {
		if strings.Contains(name, "__") {
			return nil, fmt.Errorf("invalid direct Action name %q", name)
		}
		if group.Reflected() {
			definition.AllowedProfiles = []string{group.ServiceProfileID}
			if group.CallerProfileID != "" {
				definition.AllowedProfiles = append(definition.AllowedProfiles, group.CallerProfileID)
				slices.Sort(definition.AllowedProfiles)
			}
			actions[name] = definition
			continue
		}
		definition.AllowedProfiles = []string{group.CallerProfileID}
		if group.ServiceProfileID != "" {
			definition.AllowedProfiles = append(definition.AllowedProfiles, group.ServiceProfileID)
			slices.Sort(definition.AllowedProfiles)
		}
		actions[name] = definition
	}
	return actions, nil
}

// jsonObject is a settings object as JSON; an empty object when it is absent.
func jsonObject(value *structpb.Struct) (json.RawMessage, error) {
	if value == nil {
		return json.RawMessage(`{}`), nil
	}
	document, err := value.MarshalJSON()
	if err != nil {
		// Such as a NaN, which has no JSON representation.
		return nil, errors.New("must be a JSON object")
	}
	return document, nil
}

func checkLength(name, value string, minimum, maximum int) error {
	if length := utf8.RuneCountInString(value); length < minimum || length > maximum {
		return fmt.Errorf("%s must be %d to %d characters", name, minimum, maximum)
	}
	return nil
}

// IsKey is whether s is a lowercase key of at most 200 characters, such as a group or profile ID.
func IsKey(s string) bool {
	return utf8.RuneCountInString(s) <= maxKeyLength && keyPattern.MatchString(s)
}

// IsActionName is whether s is an Action identifier of at most 200 ASCII characters.
func IsActionName(s string) bool {
	return utf8.RuneCountInString(s) <= maxKeyLength && actionNamePattern.MatchString(s)
}
