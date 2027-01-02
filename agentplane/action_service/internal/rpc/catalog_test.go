package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func watchCatalog(t *testing.T, groups string) *catalog.Catalog {
	t.Helper()
	settings, err := settingstest.Settings(`grpc_endpoints:
  test-history:
    target: test-history:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
action_groups: `+groups, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := catalog.New(settings.GetActionGroups(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// testCatalog holds an MCP group whose direct tools name an Action it offers and one it does not, an MCP group that
// is unavailable, and a wait group.
func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	groups := watchCatalog(t, `{
	"test-mcp": {"title": "test MCP group", "description": "test MCP group description", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "test MCP executor", "mcp_config": {"streamable_http": {"url": "https://mcp.test.example/mcp", "no_auth": {}}}}, "direct_tools": ["test-read", "test-undiscovered"]},
	"test-offline": {"title": "test offline group", "description": "test offline group description", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "test offline executor"}, "available": false, "direct_tools": ["test-read"]},
	"test-wait": {"title": "test wait group", "description": "test wait group description", "executor": {"executor_kind": "EXECUTOR_KIND_HISTORY_WAIT", "description": "test wait executor", "endpoint": "test-history"}}
}`)
	offerTool(t, groups, "test-mcp", "test-read", "test read description", `{"type":"object","properties":{"test-path":{"type":"string"}},"required":["test-path"]}`)
	groups.Update("test-mcp", func(g *catalog.Group) {
		read := g.Actions["test-read"]
		read.Title = new("Test read")
		read.Annotations = &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
		g.Actions["test-read"] = read
	})
	offerTool(t, groups, "test-mcp", "test-list", "test list description", `{}`)
	offerTool(t, groups, "test-mcp", "test-delete", "test delete description", `{}`)
	offerTool(t, groups, "test-offline", "test-read", "test read description", `{}`)
	return groups
}

// offlineHealth is the test-offline group's connection as an MCP executor would report it.
func offlineHealth(detail string) *action_servicepb.McpHealth {
	return &action_servicepb.McpHealth{
		State:    action_servicepb.McpLifecycle_MCP_LIFECYCLE_DISCONNECTED,
		Reason:   action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_CONNECT_FAILED.Enum(),
		Detail:   &detail,
		RetryAt:  timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Failures: 3,
	}
}

func testReadAction(t *testing.T) *action_servicepb.Action {
	t.Helper()
	schema, err := structpb.NewStruct(map[string]any{
		"type": "object", "properties": map[string]any{"test-path": map[string]any{"type": "string"}}, "required": []any{"test-path"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &action_servicepb.Action{
		Group: "test-mcp", Name: "test-read", Description: "test read description", InputSchema: schema,
		InputSchemaValidation: &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED},
		Title:                 proto.String("Test read"),
		Annotations:           &action_servicepb.ToolAnnotations{ReadOnlyHint: proto.Bool(true), OpenWorldHint: proto.Bool(false)},
		ProfileMode:           action_servicepb.ActionProfileMode_ACTION_PROFILE_MODE_UNPROFILED,
	}
}

// testCatalogViews are the groups of testCatalog, with the test-offline group's health, as an operator reads them.
func testCatalogViews(t *testing.T, health *action_servicepb.McpHealth) []*action_servicepb.ActionGroup {
	t.Helper()
	return []*action_servicepb.ActionGroup{
		{
			Key: "test-mcp", Title: "test MCP group", Description: "test MCP group description",
			ExecutorKind: action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP, ExecutorDescription: "test MCP executor",
			Available: true,
			Actions: []*action_servicepb.Action{
				{
					Group: "test-mcp", Name: "test-delete", Description: "test delete description", InputSchema: &structpb.Struct{},
					InputSchemaValidation: &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED},
					ProfileMode:           action_servicepb.ActionProfileMode_ACTION_PROFILE_MODE_UNPROFILED,
				},
				{
					Group: "test-mcp", Name: "test-list", Description: "test list description", InputSchema: &structpb.Struct{},
					InputSchemaValidation: &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED},
					ProfileMode:           action_servicepb.ActionProfileMode_ACTION_PROFILE_MODE_UNPROFILED,
				},
				testReadAction(t),
			},
			// The group does not offer test-undiscovered.
			DirectTools: []string{"test-read"},
		},
		{
			Key: "test-offline", Title: "test offline group", Description: "test offline group description",
			ExecutorKind: action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP, ExecutorDescription: "test offline executor",
			Health: health,
		},
		{
			Key: "test-wait", Title: "test wait group", Description: "test wait group description",
			ExecutorKind: action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY_WAIT, ExecutorDescription: "test wait executor",
			Available: true,
		},
	}
}

// withoutDetail is the views as a workload reads them.
func withoutDetail(views []*action_servicepb.ActionGroup) []*action_servicepb.ActionGroup {
	workload := make([]*action_servicepb.ActionGroup, len(views))
	for i, view := range views {
		workload[i] = proto.CloneOf(view)
		if workload[i].Health != nil {
			workload[i].Health.Detail = nil
		}
	}
	return workload
}

func equalGroups(got, want []*action_servicepb.ActionGroup) bool {
	return slices.EqualFunc(got, want, func(a, b *action_servicepb.ActionGroup) bool { return proto.Equal(a, b) })
}

func TestTheCatalogReadsTheSameForEveryPrincipalButForHealthDetail(t *testing.T) {
	groups := testCatalog(t)
	health := offlineHealth("test detail naming https://mcp.test.example")
	groups.Update("test-offline", func(group *catalog.Group) { group.Health = health })
	s := serveWith(t, groups)
	operatorView := testCatalogViews(t, health)
	for name, read := range map[string]struct {
		token string
		want  []*action_servicepb.ActionGroup
	}{
		"a caller":         {callerCertificate, withoutDetail(operatorView)},
		"a service reader": {readerCertificate, withoutDetail(operatorView)},
		"an operator":      {s.operatorToken, operatorView},
	} {
		got, err := s.client.ListActionGroups(as(t, read.token), &action_servicepb.ListActionGroupsRequest{})
		if err != nil || !equalGroups(got.GetActionGroups(), read.want) {
			t.Errorf("%s reads %v, %v\nwant %v", name, got, err, read.want)
		}
	}
	_, err := s.client.ListActionGroups(as(t, validKubernetesToken), &action_servicepb.ListActionGroupsRequest{})
	wantCode(t, "a Kubernetes bearer's read", err, codes.Unauthenticated)
}

func TestListActionGroupsProjectsTheAuthorizedCatalog(t *testing.T) {
	groups := testCatalog(t)
	health := offlineHealth("test private endpoint")
	groups.Update("test-offline", func(group *catalog.Group) { group.Health = health })
	s := serveWith(t, groups)
	ctx := as(t, callerCertificate)

	request := &action_servicepb.ListActionGroupsRequest{
		FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"actions", "available", "health.state", "health.detail"}},
	}
	full := withoutDetail(testCatalogViews(t, health))
	want := []*action_servicepb.ActionGroup{
		{Key: "test-mcp", Available: true, Actions: full[0].GetActions()},
		{Key: "test-offline", Health: &action_servicepb.McpHealth{State: health.GetState()}},
		{Key: "test-wait", Available: true},
	}
	got, err := s.client.ListActionGroups(ctx, request)
	if err != nil || !equalGroups(got.GetActionGroups(), want) {
		t.Fatalf("masked catalog = %v, %v; want %v", got, err, want)
	}

	// A later unmasked read still sees the complete catalog the caller can read.
	got, err = s.client.ListActionGroups(ctx, &action_servicepb.ListActionGroupsRequest{})
	if err != nil || !equalGroups(got.GetActionGroups(), full) {
		t.Errorf("unmasked catalog = %v, %v; want %v", got, err, full)
	}
}

func TestListActionGroupsProjectsEachActionName(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	got, err := s.client.ListActionGroups(as(t, callerCertificate), &action_servicepb.ListActionGroupsRequest{
		FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"actions.name"}},
	})
	want := []*action_servicepb.ActionGroup{
		{Key: "test-mcp", Actions: []*action_servicepb.Action{{Name: "test-delete"}, {Name: "test-list"}, {Name: "test-read"}}},
		{Key: "test-offline"},
		{Key: "test-wait"},
	}
	if err != nil || !equalGroups(got.GetActionGroups(), want) {
		t.Fatalf("masked catalog = %v, %v; want keys and Action names only", got, err)
	}
}

func TestListActionGroupsRejectsTheSameInvalidPathsAsWatch(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	ctx := as(t, callerCertificate)
	for name, paths := range map[string][]string{
		"empty mask":             {},
		"unknown path":           {"unknown"},
		"repeated scalar prefix": {"direct_tools.name"},
		"map prefix":             {"actions.input_schema.fields.name"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.client.ListActionGroups(ctx, &action_servicepb.ListActionGroupsRequest{
				FieldMask: &fieldmaskpb.FieldMask{Paths: paths},
			})
			wantCode(t, name, err, codes.InvalidArgument)
		})
	}
}

func TestGetActionAnswersEveryPrincipalAndRefusesWhatTheCatalogDoesNotOffer(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	for name, token := range map[string]string{"a caller": callerCertificate, "a service reader": readerCertificate, "an operator": s.operatorToken} {
		got, err := s.client.GetAction(as(t, token), &action_servicepb.GetActionRequest{GroupKey: "test-mcp", ActionKey: "test-read"})
		if err != nil || !proto.Equal(got.GetAction(), testReadAction(t)) {
			t.Errorf("%s reads %v, %v", name, got, err)
		}
	}
	for name, refused := range map[string]struct {
		group, action string
		code          codes.Code
	}{
		"an unknown group":                              {"test-unknown", "test-read", codes.NotFound},
		"an Action the group does not offer":            {"test-mcp", "test-unknown", codes.NotFound},
		"an unavailable group's Action":                 {"test-offline", "test-read", codes.Unavailable},
		"an Action an unavailable group does not offer": {"test-offline", "test-unknown", codes.Unavailable},
	} {
		_, err := s.client.GetAction(as(t, callerCertificate), &action_servicepb.GetActionRequest{GroupKey: refused.group, ActionKey: refused.action})
		wantCode(t, name, err, refused.code)
	}
	_, err := s.client.GetAction(as(t, validKubernetesToken), &action_servicepb.GetActionRequest{GroupKey: "test-mcp", ActionKey: "test-read"})
	wantCode(t, "a Kubernetes bearer's read", err, codes.Unauthenticated)
}

func TestNativeActionServiceServesTheCatalogReads(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	listed, err := s.client.ListActionGroups(as(t, callerCertificate), &action_servicepb.ListActionGroupsRequest{})
	if err != nil || !equalGroups(listed.GetActionGroups(), testCatalogViews(t, nil)) {
		t.Errorf("the catalog: %v, %v", listed, err)
	}
	action, err := s.client.GetAction(as(t, callerCertificate), &action_servicepb.GetActionRequest{GroupKey: "test-mcp", ActionKey: "test-read"})
	if err != nil || !proto.Equal(action.GetAction(), testReadAction(t)) {
		t.Errorf("an Action: %v, %v", action, err)
	}
	for name, tc := range map[string]struct {
		request *action_servicepb.GetActionRequest
		code    codes.Code
	}{
		"missing group":     {&action_servicepb.GetActionRequest{ActionKey: "test-read"}, codes.InvalidArgument},
		"missing Action":    {&action_servicepb.GetActionRequest{GroupKey: "test-mcp"}, codes.InvalidArgument},
		"unknown Action":    {&action_servicepb.GetActionRequest{GroupKey: "test-mcp", ActionKey: "test-unknown"}, codes.NotFound},
		"unavailable group": {&action_servicepb.GetActionRequest{GroupKey: "test-offline", ActionKey: "test-read"}, codes.Unavailable},
	} {
		_, err := s.client.GetAction(as(t, callerCertificate), tc.request)
		wantCode(t, name, err, tc.code)
	}
	_, err = s.client.GetExecutionProfile(as(t, callerCertificate), &action_servicepb.GetExecutionProfileRequest{})
	wantCode(t, "missing profile ID", err, codes.InvalidArgument)
}

type groupStream = grpc.ServerStreamingClient[action_servicepb.WatchActionGroupsResponse]

func (s *served) watchMCPGroups(t *testing.T, ctx context.Context) groupStream {
	t.Helper()
	stream, err := s.client.WatchActionGroups(ctx, &action_servicepb.WatchActionGroupsRequest{ExecutorKinds: []action_servicepb.ExecutorKind{action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP}})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

// wantGroupUpsert reads the next frame, which must be an upsert of the group as want shows it.
func wantGroupUpsert(t *testing.T, what string, stream groupStream, want *action_servicepb.ActionGroup) {
	t.Helper()
	frame, err := stream.Recv()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if !proto.Equal(frame.GetUpsert(), want) {
		t.Errorf("%s: frame %v\nwant an upsert of %v", what, frame, want)
	}
}

func TestOpenGroupWatchFollowsDiscoveryByAnotherRequest(t *testing.T) {
	groups := newCatalog(t, `{"threads":{"title":"t","description":"d","available":true,"executor":{"executor_kind":"EXECUTOR_KIND_MCP","description":"rpc"}}}`)
	group, _ := groups.Group("threads")
	var reads atomic.Int32
	group.Discover = func(context.Context) (map[string]catalog.ActionDefinition, error) {
		name := "ReadThread"
		if reads.Add(1) > 1 {
			name = "FetchThread"
		}
		actions := map[string]catalog.ActionDefinition{name: {Description: "read a thread", InputSchema: json.RawMessage(`{"type":"object"}`)}}
		groups.Update("threads", func(g *catalog.Group) { g.ObservedActions = actions })
		return actions, nil
	}
	s := serveWith(t, groups)
	ctx, cancel := context.WithTimeout(as(t, callerCertificate), 10*time.Second)
	defer cancel()
	stream, err := s.client.WatchActionGroups(ctx, &action_servicepb.WatchActionGroupsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	opening := grpcstream.Opening(t, stream)
	if len(opening) != 1 || len(opening[0].Actions) != 1 || opening[0].Actions[0].Name != "ReadThread" {
		t.Fatalf("opening: %v", opening)
	}
	list, err := s.client.ListActionGroups(ctx, &action_servicepb.ListActionGroupsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	wantGroupUpsert(t, "observed rename", stream, list.ActionGroups[0])
	if got := reads.Load(); got != 2 {
		t.Fatalf("got %d discoveries, want only opening and list", got)
	}
}

func TestAGroupWatchSendsTheMCPGroupsThenEachChangeItsPrincipalSees(t *testing.T) {
	groups := testCatalog(t)
	s := serveWith(t, groups)
	workload := s.watchMCPGroups(t, as(t, callerCertificate))
	operator := s.watchMCPGroups(t, as(t, s.operatorToken))
	// The MCP groups as ListActionGroups shows them; the wait group is not streamed.
	mcpGroups := testCatalogViews(t, nil)[:2]
	for name, stream := range map[string]groupStream{"the workload's": workload, "the operator's": operator} {
		if opening := grpcstream.Opening(t, stream); !equalGroups(opening, mcpGroups) {
			t.Errorf("%s opening: %v", name, opening)
		}
	}

	first := testCatalogViews(t, offlineHealth("test first detail"))
	groups.Update("test-offline", func(group *catalog.Group) { group.Health = first[1].Health })
	wantGroupUpsert(t, "the workload's upsert of the new health", workload, withoutDetail(first)[1])
	wantGroupUpsert(t, "the operator's upsert of the new health", operator, first[1])
	// A change only the operator sees, then one of a group no watch streams.
	second := testCatalogViews(t, offlineHealth("test second detail"))
	groups.Update("test-offline", func(group *catalog.Group) { group.Health = second[1].Health })
	wantGroupUpsert(t, "the operator's upsert of the new detail", operator, second[1])
	groups.Update("test-wait", func(group *catalog.Group) { group.Available = false })
	// The next change both see is the next frame of each.
	groups.Update("test-mcp", func(group *catalog.Group) { group.Available = false })
	unavailable := proto.CloneOf(second[0])
	unavailable.Available, unavailable.Actions, unavailable.DirectTools = false, nil, nil
	wantGroupUpsert(t, "the workload's upsert of an unavailable group", workload, unavailable)
	wantGroupUpsert(t, "the operator's upsert of an unavailable group", operator, unavailable)
}

// holdDeadline is the client's deadline for a watch of a catalog that does not change, which ends it.
const holdDeadline = 3 * time.Second

func TestAGroupWatchOfACatalogThatDoesNotChangeHoldsUntilTheClientsDeadline(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	ctx, cancel := context.WithTimeout(as(t, callerCertificate), holdDeadline)
	defer cancel()
	stream := s.watchMCPGroups(t, ctx)
	grpcstream.Opening(t, stream)
	grpcstream.WantEnd(t, "a watch with nothing more to send", stream, codes.DeadlineExceeded)
}

func TestAGroupWatchOpensWithEachMCPGroupInKeyOrder(t *testing.T) {
	settings := map[string]any{"test-wait": map[string]any{
		"title": "t", "description": "d",
		"executor": map[string]any{"executor_kind": "EXECUTOR_KIND_HISTORY_WAIT", "description": "e", "endpoint": "test-history"},
	}}
	empty, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for i := range 3 {
		key := fmt.Sprintf("test-group-%03d", i)
		keys = append(keys, key)
		settings[key] = map[string]any{"title": "t", "description": "d", "executor": map[string]any{"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}}
	}
	full, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}

	s := serveWith(t, watchCatalog(t, string(full)))
	var got []string
	for _, group := range grpcstream.Opening(t, s.watchMCPGroups(t, as(t, s.operatorToken))) {
		got = append(got, group.GetKey())
	}
	if !slices.Equal(got, keys) {
		t.Errorf("opening upserts %v, want the MCP groups %v in key order", got, keys)
	}

	// A catalog without MCP groups opens with caught_up alone.
	s = serveWith(t, watchCatalog(t, string(empty)))
	if opening := grpcstream.Opening(t, s.watchMCPGroups(t, as(t, s.operatorToken))); len(opening) != 0 {
		t.Errorf("the opening of no MCP group: %v", opening)
	}
}

func TestAGroupWatchRenewsOnDrainAndEndsOnceItsCredentialIsRevoked(t *testing.T) {
	groups := testCatalog(t)
	s := serveWith(t, groups)
	refused := s.watchMCPGroups(t, as(t, otherCertificate))
	grpcstream.Opening(t, refused)
	s.revokeCertificate(t, otherCertificate)
	// A change is not sent once the bearer is refused.
	groups.Update("test-mcp", func(group *catalog.Group) { group.Available = false })
	grpcstream.WantEnd(t, "a revoked credential's watch", refused, codes.Unauthenticated)

	renewed := s.watchMCPGroups(t, as(t, callerCertificate))
	grpcstream.Opening(t, renewed)
	s.gate.Drain()
	if frame, err := renewed.Recv(); err != nil || frame.GetReconnectRequired() == nil {
		t.Errorf("frame %v, %v; want reconnect_required", frame, err)
	}
	grpcstream.WantEnd(t, "the watch after reconnect_required", renewed, codes.OK)
}

func TestGroupWatchDefaultsToAllKindsAndComparesSelectedFields(t *testing.T) {
	groups := testCatalog(t)
	s := serveWith(t, groups)
	stream, err := s.client.WatchActionGroups(as(t, callerCertificate), &action_servicepb.WatchActionGroupsRequest{
		FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"available", "actions.name"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	opening := grpcstream.Opening(t, stream)
	want := []*action_servicepb.ActionGroup{
		{Key: "test-mcp", Available: true, Actions: []*action_servicepb.Action{{Name: "test-delete"}, {Name: "test-list"}, {Name: "test-read"}}},
		{Key: "test-offline"},
		{Key: "test-wait", Available: true},
	}
	if !equalGroups(opening, want) {
		t.Fatalf("projected groups = %v", opening)
	}
	groups.Update("test-mcp", func(group *catalog.Group) { group.Health = offlineHealth("ignored") })
	groups.Update("test-wait", func(group *catalog.Group) { group.Available = false })
	wantGroupUpsert(t, "built-in withdrawal", stream, &action_servicepb.ActionGroup{Key: "test-wait"})
}

func TestGroupWatchRejectsInvalidSelectors(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	for _, request := range []*action_servicepb.WatchActionGroupsRequest{
		{ExecutorKinds: []action_servicepb.ExecutorKind{0}},
		{ExecutorKinds: []action_servicepb.ExecutorKind{999}},
		{FieldMask: &fieldmaskpb.FieldMask{}},
		{FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"direct_tools.name"}}},
		{FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"unknown"}}},
	} {
		stream, err := s.client.WatchActionGroups(as(t, callerCertificate), request)
		if err != nil {
			t.Fatal(err)
		}
		grpcstream.WantEnd(t, "invalid selector", stream, codes.InvalidArgument)
	}
}

func TestMCPPageGroupFilterThroughNativeGRPC(t *testing.T) {
	s := serveWith(t, testCatalog(t))
	stream, err := s.client.WatchActionGroups(as(t, callerCertificate), &action_servicepb.WatchActionGroupsRequest{
		ExecutorKinds: []action_servicepb.ExecutorKind{action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP},
	})
	if err != nil {
		t.Fatal(err)
	}
	if opening := grpcstream.Opening(t, stream); !equalGroups(opening, testCatalogViews(t, nil)[:2]) {
		t.Fatalf("MCP opening received %v", opening)
	}
}
