package environmenttemplate

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records/recordstest"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"
	corev1 "k8s.io/api/core/v1"
)

type service struct {
	*recordstest.Store[*structpb.Struct]
}

func (f service) GetEnvironmentTemplate(_ context.Context, in *environmentpb.GetEnvironmentTemplateRequest, _ ...grpc.CallOption) (*environmentpb.GetEnvironmentTemplateResponse, error) {
	got, err := f.Get(in.GetName(), in.GetCreateIdempotencyKey())
	return &environmentpb.GetEnvironmentTemplateResponse{Template: &environmentpb.EnvironmentTemplate{Name: got.Name, Uid: got.UID, Spec: got.Spec}}, err
}

func (f service) CreateEnvironmentTemplate(_ context.Context, in *environmentpb.CreateEnvironmentTemplateRequest, _ ...grpc.CallOption) (*environmentpb.CreateEnvironmentTemplateResponse, error) {
	return &environmentpb.CreateEnvironmentTemplateResponse{}, f.Create(in.GetName(), in.GetIdempotencyKey(), in.GetSpec())
}

func (f service) UpdateEnvironmentTemplate(_ context.Context, in *environmentpb.UpdateEnvironmentTemplateRequest, _ ...grpc.CallOption) (*environmentpb.UpdateEnvironmentTemplateResponse, error) {
	return &environmentpb.UpdateEnvironmentTemplateResponse{}, f.Update(records.Key{Name: in.GetName(), UID: in.GetUid()}, in.GetSpec())
}

func (f service) DeleteEnvironmentTemplate(_ context.Context, in *environmentpb.DeleteEnvironmentTemplateRequest, _ ...grpc.CallOption) (*environmentpb.DeleteEnvironmentTemplateResponse, error) {
	return &environmentpb.DeleteEnvironmentTemplateResponse{}, f.Delete(records.Key{Name: in.GetName(), UID: in.GetUid()})
}

func templateSpec(image string) templatespec.EnvironmentTemplateSpec {
	return templatespec.EnvironmentTemplateSpec{
		Pod:         &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "test-runtime", Image: image}}}},
		StateVolume: templatespec.StateVolume{Name: "test-state", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}},
	}
}

func message(t *testing.T, image string) *structpb.Struct {
	t.Helper()
	spec, err := resourceproto.Encode(templateSpec(image), &structpb.Struct{})
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestEnvironmentTemplateLifecycle(t *testing.T) {
	recordstest.CheckLifecycle(t, func() *v1alpha1.EnvironmentTemplate {
		return &v1alpha1.EnvironmentTemplate{Spec: v1alpha1.EnvironmentTemplateSpec{ForProvider: templateSpec("test-image:1")}}
	}, func(store *recordstest.Store[*structpb.Struct]) records.Operations[*v1alpha1.EnvironmentTemplate, *structpb.Struct] {
		return operations(service{store})
	}, message(t, "test-image:1"), message(t, "test-image:2"),
		func(cr *v1alpha1.EnvironmentTemplate) {
			cr.Spec.ForProvider.Pod.Spec.Containers[0].Image = "test-image:2"
		})
}
