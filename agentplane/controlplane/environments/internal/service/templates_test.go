package service

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/sets"
)

// The template writer in these tests; any service SVID the fixture serves would do.
const templateWriter = peertls.AppURI

func serveTemplates(t *testing.T) environmentpb.EnvironmentServiceClient {
	t.Helper()
	objects := baseReader(t)
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(), TemplateWriters: sets.New(templateWriter),
		KubernetesStorageCluster: "test-cluster", StoragePoolWriters: sets.New(peertls.GitHubObserverURI),
		ServiceManagers: sets.New(peertls.ActionsURI),
	})
	callers := fixtureCallers()
	callers.TemplateWriters = []string{templateWriter}
	callers.StoragePoolWriters = []string{peertls.GitHubObserverURI}
	methods, err := callers.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	return environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) }))
}

func podTemplateSpec(t *testing.T, image string, extra map[string]any) *structpb.Struct {
	t.Helper()
	fields := map[string]any{
		"pod":         map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "test-runtime", "image": image}}}},
		"stateVolume": map[string]any{"name": "test-state", "claim": map[string]any{}, "layout": map[string]any{"type": "DirectoryTree"}},
	}
	for key, value := range extra {
		fields[key] = value
	}
	spec, err := structpb.NewStruct(fields)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func image(template *environmentpb.EnvironmentTemplate) string {
	containers := template.GetSpec().GetFields()["pod"].GetStructValue().GetFields()["spec"].GetStructValue().GetFields()["containers"]
	return containers.GetListValue().GetValues()[0].GetStructValue().GetFields()["image"].GetStringValue()
}

func TestOnlyTemplateWritersReachTemplates(t *testing.T) {
	rpc := serveTemplates(t)
	_, err := rpc.CreateEnvironmentTemplate(serviceContext(t, peertls.ActionsURI), &environmentpb.CreateEnvironmentTemplateRequest{
		Name: "test-template", Spec: podTemplateSpec(t, "test-image:1", nil),
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an Environment manager created a template: %v", err)
	}
}

func TestTemplateWriterManagesTemplatesByNameAndUID(t *testing.T) {
	rpc := serveTemplates(t)
	ctx := serviceContext(t, templateWriter)
	create := &environmentpb.CreateEnvironmentTemplateRequest{Name: "test-template", Spec: podTemplateSpec(t, "test-image:1", nil), IdempotencyKey: "test\x00key"}
	created, err := rpc.CreateEnvironmentTemplate(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	if created.GetTemplate().GetUid() == "" || image(created.GetTemplate()) != "test-image:1" {
		t.Fatalf("created = %v", created)
	}
	retried, err := rpc.CreateEnvironmentTemplate(ctx, create)
	if err != nil || !proto.Equal(retried.GetTemplate(), created.GetTemplate()) {
		t.Fatalf("retry = %v, %v; want the first create's template", retried, err)
	}
	byKey, err := rpc.GetEnvironmentTemplate(ctx, &environmentpb.GetEnvironmentTemplateRequest{Name: "test-template", CreateIdempotencyKey: create.IdempotencyKey})
	if err != nil || byKey.GetTemplate().GetUid() != created.GetTemplate().GetUid() {
		t.Fatalf("template by create key = %v, %v", byKey, err)
	}

	stale := &environmentpb.UpdateEnvironmentTemplateRequest{Name: "test-template", Uid: "00000000-0000-0000-0000-000000000009", Spec: podTemplateSpec(t, "test-image:2", nil)}
	if _, err := rpc.UpdateEnvironmentTemplate(ctx, stale); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("update naming another UID = %v, want FailedPrecondition", err)
	}
	updated, err := rpc.UpdateEnvironmentTemplate(ctx, &environmentpb.UpdateEnvironmentTemplateRequest{
		Name: "test-template", Uid: created.GetTemplate().GetUid(), Spec: podTemplateSpec(t, "test-image:2", nil),
	})
	if err != nil || image(updated.GetTemplate()) != "test-image:2" {
		t.Fatalf("update = %v, %v", updated, err)
	}
	got, err := rpc.GetEnvironmentTemplate(ctx, &environmentpb.GetEnvironmentTemplateRequest{Name: "test-template"})
	if err != nil || !proto.Equal(got.GetTemplate(), updated.GetTemplate()) {
		t.Fatalf("get after update = %v, %v; want %v", got, err, updated)
	}

	if _, err := rpc.DeleteEnvironmentTemplate(ctx, &environmentpb.DeleteEnvironmentTemplateRequest{Name: "test-template", Uid: created.GetTemplate().GetUid()}); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.GetEnvironmentTemplate(ctx, &environmentpb.GetEnvironmentTemplateRequest{Name: "test-template"}); status.Code(err) != codes.NotFound {
		t.Fatalf("get after delete = %v, want NotFound", err)
	}
	if _, err := rpc.CreateEnvironmentTemplate(ctx, create); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("retry after delete = %v, want AlreadyExists", err)
	}
}

func TestTemplateCreateRetryRecoversAnnotationsWithNUL(t *testing.T) {
	rpc := serveTemplates(t)
	ctx := serviceContext(t, templateWriter)
	const note = "before\x00after"
	spec := podTemplateSpec(t, "test-image:1", nil)
	pod := spec.Fields["pod"].GetStructValue()
	pod.Fields["metadata"] = structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
		"annotations": structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
			"test.example/note": structpb.NewStringValue(note),
		}}),
	}})
	request := &environmentpb.CreateEnvironmentTemplateRequest{Name: "test-template", Spec: spec, IdempotencyKey: "test-key"}
	created, err := rpc.CreateEnvironmentTemplate(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	retried, err := rpc.CreateEnvironmentTemplate(ctx, request)
	if err != nil || retried.GetTemplate().GetUid() != created.GetTemplate().GetUid() {
		t.Fatalf("retry = %v, %v; want the original template", retried, err)
	}
	metadata := retried.GetTemplate().GetSpec().GetFields()["pod"].GetStructValue().GetFields()["metadata"].GetStructValue()
	got := metadata.GetFields()["annotations"].GetStructValue().GetFields()["test.example/note"].GetStringValue()
	if got != note {
		t.Fatalf("stored annotation = %q, want %q", got, note)
	}
}

func TestTemplateWritesRefuseSpecsThatCannotStartAnEnvironment(t *testing.T) {
	rpc := serveTemplates(t)
	ctx := serviceContext(t, templateWriter)
	for name, spec := range map[string]*structpb.Struct{
		"unknown field": podTemplateSpec(t, "test-image:1", map[string]any{"testUnknownField": true}),
		"two kinds":     podTemplateSpec(t, "test-image:1", map[string]any{"vm": map[string]any{}}),
		"disk workspace on a Pod": podTemplateSpec(t, "test-image:1", map[string]any{"workspaceVolume": map[string]any{
			"name": "test-workspace", "claim": map[string]any{}, "layout": map[string]any{"type": "RawDiskImage", "filesystem": "ext4"},
		}}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := rpc.CreateEnvironmentTemplate(ctx, &environmentpb.CreateEnvironmentTemplateRequest{Name: "test-template", Spec: spec})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("create = %v, want InvalidArgument", err)
			}
		})
	}
}

func TestEnvironmentManagersListTheStoredTemplates(t *testing.T) {
	rpc := serveTemplates(t)
	for _, name := range []string{"test-template-z", "test-template-a"} {
		create := &environmentpb.CreateEnvironmentTemplateRequest{Name: name, Spec: podTemplateSpec(t, "test-image:1", nil)}
		if _, err := rpc.CreateEnvironmentTemplate(serviceContext(t, templateWriter), create); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := rpc.ListEnvironmentTemplates(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentTemplatesRequest{})
	if err != nil || !slices.Equal(listed.GetNames(), []string{"test-template-a", "test-template-z"}) {
		t.Fatalf("listed templates = %v, %v", listed.GetNames(), err)
	}
}

func TestPoolWriterCannotManageVolumes(t *testing.T) {
	rpc := serveTemplates(t)
	writer := serviceContext(t, peertls.GitHubObserverURI)
	create := testPool("archive", nil)
	pool, err := rpc.CreateStoragePool(writer, create)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.ListVolumes(writer, &environmentpb.ListVolumesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("pool writer saw volumes: %v", err)
	}
	if _, err := rpc.AssignVolumePool(writer, &environmentpb.AssignVolumePoolRequest{PoolUid: pool.Pool.Uid}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("pool writer reached assignment: %v", err)
	}
	if _, err := rpc.DeleteStoragePool(serviceContext(t, templateWriter), &environmentpb.DeleteStoragePoolRequest{Uid: pool.Pool.Uid}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("template writer deleted pool: %v", err)
	}
}
