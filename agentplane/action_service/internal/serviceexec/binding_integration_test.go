package serviceexec_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec/fixture/catalogpb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	test "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/reflection"
	v1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

type inventory struct {
	catalogpb.UnimplementedCatalogServiceServer
}

func (inventory) ReadItem(_ context.Context, req *catalogpb.ReadItemRequest) (*catalogpb.ReadItemResponse, error) {
	if id, ok := req.Key.(*catalogpb.ReadItemRequest_ItemId); !ok || id.ItemId != 0 {
		return nil, status.Error(codes.NotFound, "unknown item")
	}
	return &catalogpb.ReadItemResponse{Item: &catalogpb.Item{DisplayName: "pear", Quantity: 3}}, nil
}

func (inventory) PutItem(_ context.Context, req *catalogpb.PutItemRequest) (*catalogpb.PutItemResponse, error) {
	if req.DisplayName == "reserved" {
		return nil, status.Error(codes.PermissionDenied, "reserved name")
	}
	return &catalogpb.PutItemResponse{Item: &catalogpb.Item{DisplayName: req.DisplayName, Quantity: req.Quantity, SpareLabels: req.SpareLabels, Attributes: req.Attributes}}, nil
}

// Simulate rolling out PutItem on a running peer. Only reflection changes;
// both generated handlers remain registered on the same connection.
type rollout struct {
	*protoregistry.Files
	old      protoreflect.ServiceDescriptor
	upgraded atomic.Bool
}

func (r *rollout) FindDescriptorByName(name protoreflect.FullName) (protoreflect.Descriptor, error) {
	if name == r.old.FullName() && !r.upgraded.Load() {
		return r.old, nil
	}
	return r.Files.FindDescriptorByName(name)
}

func TestReflectedActions(t *testing.T) {
	linked := test.Local(&catalogpb.CatalogService_ServiceDesc)
	file := protodesc.ToFileDescriptorProto(linked.ParentFile())
	svc := file.Service[linked.Index()]
	i := linked.Methods().ByName("PutItem").Index()
	svc.Method = append(svc.Method[:i], svc.Method[i+1:]...)
	old, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	peer := &rollout{Files: protoregistry.GlobalFiles, old: old.Services().ByName(linked.Name())}
	server := grpc.NewServer(grpc.UnaryInterceptor(actionstatus.Mark))
	catalogpb.RegisterCatalogServiceServer(server, inventory{})
	v1.RegisterServerReflectionServer(server, reflection.NewServerV1(reflection.ServerOptions{Services: server, DescriptorResolver: peer}))
	conn := grpcserver.ConnectInMemory(t, server)

	discover := func() *serviceexec.Group {
		t.Helper()
		remote, err := discovery.Service(t.Context(), conn, linked.FullName())
		if err != nil {
			t.Fatal(err)
		}
		ex := serviceexec.NewGroup(serviceexec.Connections{Delegated: conn})
		if err := ex.AddUnaryMethods(remote, time.Second); err != nil {
			t.Fatal(err)
		}
		return ex
	}

	before := discover().Actions()
	if len(before) != 1 || before["ReadItem"].Description != "Read one item." {
		t.Fatalf("expected only the reflected read before rollout, got %v", before)
	}
	if _, duplicate := before["read_item"]; duplicate {
		t.Fatal("legacy alias appeared in discovery")
	}
	reads, err := rpctool.NewCatalog([]rpctool.Peer{{
		Group: "inventory", Conn: conn, Service: linked.FullName(),
		RefreshInterval: time.Minute, RefreshTimeout: 10 * time.Second, RequestTimeout: 30 * time.Second,
	}})
	if err != nil {
		t.Fatal(err)
	}
	refresh := func() *rpctool.Tool {
		t.Helper()
		if err := reads.Refresh(t.Context(), "inventory"); err != nil {
			t.Fatal(err)
		}
		got := reads.Tools()
		var read, write *rpctool.Tool
		for _, tool := range got {
			switch tool.Name {
			case "ReadItem":
				read = tool
			case "PutItem":
				write = tool
			}
		}
		if read == nil || !read.Read || (!peer.upgraded.Load() && len(got) != 1) || (peer.upgraded.Load() && (len(got) != 2 || write == nil || write.Read)) {
			t.Fatalf("unexpected tool catalog: %v", got)
		}
		return read
	}
	original := refresh()
	offline, cancel := context.WithCancel(t.Context())
	cancel()
	if err := reads.Refresh(offline, "inventory"); err == nil || len(reads.Tools()) != 0 {
		t.Fatalf("failed refresh must withdraw reads: %v", err)
	}
	if _, err := original.Call(t.Context(), []byte(`{"item_id":"0"}`)); err == nil {
		t.Fatal("withdrawn read remained callable")
	}
	original = refresh()
	peer.upgraded.Store(true)
	current := refresh()
	if _, err := original.Call(t.Context(), []byte(`{"item_id":"0"}`)); err == nil {
		t.Fatal("stale binding survived service rollout")
	}
	if _, err := current.Call(t.Context(), []byte(`{"item_id":"0","include_private":true}`)); !errors.Is(err, rpctool.ErrInvalidArguments) {
		t.Fatalf("hidden argument: %v", err)
	}
	if _, err := current.Call(t.Context(), []byte(`{"item_id":"0"}`)); err != nil {
		t.Fatal(err)
	}
	ex := discover()
	actions := ex.Actions()
	read, save := actions["ReadItem"], actions["PutItem"]
	if len(actions) != 2 || save.Description != "Save an item." || save.Title == nil || *save.Title != "PutItem" {
		t.Fatalf("expected ReadItem and PutItem, got %v", actions)
	}
	for _, legacy := range []string{"read_item", "save"} {
		if _, found := actions[legacy]; found {
			t.Fatalf("legacy alias %q appeared in discovery", legacy)
		}
		if _, found := actions[legacy]; found {
			t.Fatalf("legacy alias %q resolved to a reflected Action", legacy)
		}
	}
	for name, def := range actions {
		if def.Annotations == nil || def.Annotations.ReadOnlyHint == nil || *def.Annotations.ReadOnlyHint != (name == "ReadItem") {
			t.Errorf("wrong read-only hint for %s: %+v", name, def.Annotations)
		}
	}

	t.Run("schema", func(t *testing.T) {
		schema := jsonassert.Decode[struct {
			Properties map[string]struct {
				Description      string
				Minimum, Maximum int
				Properties       map[string]struct{ Description string }
			}
		}](t, save.InputSchema)
		label := schema.Properties["display_name"].Description
		if !strings.Contains(label, "Label on the shelf.") || !strings.Contains(label, "max_bytes") {
			t.Errorf("missing field help or remaining byte rule: %s", label)
		}
		if q := schema.Properties["quantity"]; q.Minimum != 1 || q.Maximum != 10 || q.Description != "" {
			t.Errorf("quantity bounds: %+v", q)
		}
		// Each Label rule became a schema keyword, so no description repeats it.
		for field, prop := range schema.Properties["label"].Properties {
			if prop.Description != "" {
				t.Errorf("label.%s description: %s", field, prop.Description)
			}
		}
		for _, args := range []map[string]any{
			{},
			{"item_id": 0},
			{"item_id": "01"},
			{"itemId": "1"},
			{"item_id": "1", "alias": "pear"},
			{"include_private": true},
			{"slot": 1, "after_uid": "batch-7"},
		} {
			if err := read.Arguments.Validate(t.Context(), args); err == nil {
				t.Errorf("read schema accepted %v", args)
			}
		}
		for _, args := range []map[string]any{{"slot": 1}, {"alias": "pear", "after_uid": "0b9f2d4e-6a1c-4e8b-9f3d-2c5a7e1b4d60"}} {
			if err := read.CheckArguments(t.Context(), args); err != nil {
				t.Errorf("read refused %v: %v", args, err)
			}
		}
		withLabel := func(edit func(map[string]any)) map[string]any {
			l := map[string]any{"batch_uid": "0b9f2d4e-6a1c-4e8b-9f3d-2c5a7e1b4d60", "code": "AB1", "shelf": "SHELF_BOTTOM", "overflow_shelf": "SHELF_MIDDLE", "bin": 2}
			edit(l)
			return map[string]any{"display_name": "pear", "quantity": 3, "label": l}
		}
		for _, args := range []map[string]any{
			{"display_name": "pear"},
			{"quantity": 3},
			{"display_name": "pear", "quantity": 11},
			withLabel(func(l map[string]any) { l["batch_uid"] = "batch-7" }),
			withLabel(func(l map[string]any) { l["code"] = "ab1" }),
			withLabel(func(l map[string]any) { delete(l, "code") }),
			withLabel(func(l map[string]any) { l["shelf"] = "SHELF_MIDDLE" }),
			withLabel(func(l map[string]any) { l["overflow_shelf"] = "SHELF_BOTTOM" }),
			withLabel(func(l map[string]any) { delete(l, "bin") }),
			withLabel(func(l map[string]any) { l["aisle"] = "north" }),
		} {
			if err := save.Arguments.Validate(t.Context(), args); err == nil {
				t.Errorf("write schema accepted %v", args)
			}
		}
		spare := func(labels map[string]any, attributes any) map[string]any {
			args := withLabel(func(map[string]any) {})
			args["spare_labels"] = labels
			if attributes != nil {
				args["attributes"] = attributes
			}
			return args
		}
		valid := withLabel(func(map[string]any) {})["label"]
		for _, args := range []map[string]any{
			spare(map[string]any{"a": map[string]any{"code": "AB1"}}, nil),
			spare(map[string]any{"a": valid, "b": valid, "c": valid}, nil),
			spare(map[string]any{"a": valid}, "green"),
		} {
			if err := save.Arguments.Validate(t.Context(), args); err == nil {
				t.Errorf("map or Struct schema accepted %v", args)
			}
		}
		for _, args := range []map[string]any{
			withLabel(func(map[string]any) {}),
			withLabel(func(l map[string]any) { delete(l, "bin"); l["aisle"] = "north" }),
			spare(map[string]any{"a": valid, "b": valid}, map[string]any{"color": "green", "sizes": []any{1, "L"}}),
		} {
			if err := save.CheckArguments(t.Context(), args); err != nil {
				t.Errorf("valid label %v: %v", args, err)
			}
		}
		overflow := map[string]any{"item_id": "18446744073709551616"}
		if err := read.CheckArguments(t.Context(), overflow); !errors.Is(err, catalog.ErrInvalidArguments) {
			t.Errorf("uint64 overflow: %v", err)
		}
		// Five characters fit the schema but exceed the eight-byte RPC limit.
		args := map[string]any{"display_name": "ééééé", "quantity": 1}
		if err := save.Arguments.Validate(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		if err := save.CheckArguments(t.Context(), args); !errors.Is(err, catalog.ErrInvalidArguments) {
			t.Errorf("byte validation: %v", err)
		}
	})

	for _, tc := range []struct {
		name, action string
		args         map[string]any
		want         string
	}{
		{"explicit zero in oneof", "ReadItem", map[string]any{"item_id": "0"}, `{"item":{"display_name":"pear","quantity":3}}`},
		{"renamed write", "PutItem", map[string]any{"display_name": "plum", "quantity": 2}, `{"item":{"display_name":"plum","quantity":2}}`},
		{
			"map and Struct", "PutItem",
			map[string]any{"display_name": "plum", "quantity": 2, "spare_labels": map[string]any{"a": map[string]any{"batch_uid": "0b9f2d4e-6a1c-4e8b-9f3d-2c5a7e1b4d60", "code": "AB1", "shelf": "SHELF_TOP", "overflow_shelf": "SHELF_MIDDLE", "aisle": "north"}}, "attributes": map[string]any{"color": "green"}},
			`{"item":{"display_name":"plum","quantity":2,"spare_labels":{"a":{"batch_uid":"0b9f2d4e-6a1c-4e8b-9f3d-2c5a7e1b4d60","code":"AB1","shelf":"SHELF_TOP","overflow_shelf":"SHELF_MIDDLE","aisle":"north"}},"attributes":{"color":"green"}}}`,
		},
		{"confirmed rejection", "PutItem", map[string]any{"display_name": "reserved", "quantity": 1}, `{"rpc_error":{"code":"PERMISSION_DENIED","message":"reserved name"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definition, found := actions[tc.action]
			if !found {
				t.Fatalf("Action %q was not offered", tc.action)
			}
			if err := definition.CheckArguments(t.Context(), tc.args); err != nil {
				t.Fatal(err)
			}
			out, err := ex.Attempt(t.Context(), test.RequestForGroup("inventory", tc.action, tc.args))
			if err != nil || out.State != store.ExecutionSucceeded {
				t.Fatalf("execution: %+v, %v", out, err)
			}
			jsonassert.RequireEqual(t, out.Result, []byte(tc.want))
		})
	}
}

func TestMissingActionDescription(t *testing.T) {
	linked := test.Local(&catalogpb.CatalogService_ServiceDesc)
	file := protodesc.ToFileDescriptorProto(linked.ParentFile())
	method := file.Service[linked.Index()].Method[linked.Methods().ByName("ReadItem").Index()]
	proto.SetExtension(method.Options, actionpb.E_Action, &actionpb.Action{Effect: actionpb.Action_EFFECT_READ})
	fd, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	group := serviceexec.NewGroup(serviceexec.Connections{})
	if err := group.AddUnaryMethods(fd.Services().ByName(linked.Name()), time.Second); err == nil || !strings.Contains(err.Error(), "missing action.description") {
		t.Fatalf("missing description: %v", err)
	}
}

type queries struct {
	action_servicepb.UnimplementedActionServiceServer
	got *action_servicepb.QueryActionRequestsRequest
}

func (q *queries) QueryActionRequests(_ context.Context, req *action_servicepb.QueryActionRequestsRequest) (*action_servicepb.QueryActionRequestsResponse, error) {
	q.got = req
	return &action_servicepb.QueryActionRequestsResponse{}, nil
}

// Well-known types arrive as the strings ProtoJSON reads, not as their messages' fields.
func TestWellKnownTypeArgumentsAreProtoJSONStrings(t *testing.T) {
	backend := new(queries)
	server := grpc.NewServer()
	action_servicepb.RegisterActionServiceServer(server, backend)
	ex, err := test.Compile(&action_servicepb.ActionService_ServiceDesc, grpcserver.ConnectInMemory(t, server), nil)
	if err != nil {
		t.Fatal(err)
	}
	query, offered := ex.Actions()["QueryActionRequests"]
	if !offered {
		t.Fatalf("the Action Service offers %v, want QueryActionRequests", ex.Actions())
	}
	for name, tc := range map[string]struct {
		field    string
		accepted any
		refused  []any
		read     func(*action_servicepb.QueryActionRequestsRequest) bool
	}{
		"a Timestamp in RFC 3339": {
			"created_since", "2026-01-02T03:04:05Z",
			[]any{"yesterday", map[string]any{"seconds": 1}},
			func(got *action_servicepb.QueryActionRequestsRequest) bool {
				return got.GetCreatedSince().AsTime().Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
			},
		},
		"a FieldMask of lowerCamelCase paths": {
			"field_mask", "state,callerIdentity",
			[]any{"caller_identity", map[string]any{"paths": []any{"state"}}},
			func(got *action_servicepb.QueryActionRequestsRequest) bool {
				return slices.Equal(got.GetFieldMask().GetPaths(), []string{"state", "caller_identity"})
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{tc.field: tc.accepted}
			if err := query.CheckArguments(t.Context(), args); err != nil {
				t.Fatalf("%v: %v", tc.accepted, err)
			}
			for _, refused := range tc.refused {
				if err := query.CheckArguments(t.Context(), map[string]any{tc.field: refused}); !errors.Is(err, catalog.ErrInvalidArguments) {
					t.Errorf("%v: %v, want invalid arguments", refused, err)
				}
			}
			out, err := ex.Attempt(t.Context(), test.RequestForGroup("actions", "QueryActionRequests", args))
			if err != nil || out.State != store.ExecutionSucceeded {
				t.Fatalf("execution: %+v, %v", out, err)
			}
			if !tc.read(backend.got) {
				t.Errorf("the backend read %v", backend.got)
			}
		})
	}
}
