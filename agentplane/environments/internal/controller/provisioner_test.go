package sandboxcontroller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestProvisionerLifecycle(t *testing.T) {
	for _, kind := range []string{"Pod", "VM", "Firecracker"} {
		t.Run(kind, func(t *testing.T) {
			template := testTemplate("worker:v1")
			switch kind {
			case "VM":
				template = testVMTemplate("guest:v1")
			case "Firecracker":
				template = firecrackerTemplate()
			}
			testProvisioning(t, template)
		})
	}
}

func testProvisioning(t *testing.T, template *recordstore.Template) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	scheme := testscheme.New(t)
	tracker := clienttesting.NewObjectTracker(scheme, serializer.NewCodecFactory(scheme).UniversalDecoder())
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjectTracker(tracker).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			obj.SetUID(types.UID(uuid.NewString()))
			obj.SetCreationTimestamp(metav1.Now())
			if claim, ok := obj.(*corev1.PersistentVolumeClaim); ok {
				claim.Status.Phase = corev1.ClaimPending
			}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	raw, err := json.Marshal(template.Spec)
	if err != nil {
		t.Fatal(err)
	}
	launcher := &testFirecrackerStatus{}
	const caller = peertls.SessionDispatcherURI
	svc := &Provisioner{Caller: caller, Objects: kube, Namespace: namespace, Refresh: time.Second, Firecracker: launcher, ApprovedTemplates: map[string][sha256.Size]byte{template.UID.String(): sha256.Sum256(raw)}}
	rule, err := auth.Services([]string{caller})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{}
	d := pb.ProvisioningService_ServiceDesc
	for _, method := range d.Methods {
		methods["/"+d.ServiceName+"/"+method.MethodName] = rule
	}
	for _, stream := range d.Streams {
		methods["/"+d.ServiceName+"/"+stream.StreamName] = rule
	}
	server := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SandboxControllerURI, methods, func(g *grpc.Server) { pb.RegisterProvisioningServiceServer(g, svc) }, caller, peertls.ActionsURI)
	c := pb.NewProvisioningServiceClient(grpcmethods.AsCaller(server, caller))
	denied := pb.NewProvisioningServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	target := &pb.EnvironmentTarget{EnvironmentUid: sandboxUID, Name: sandboxName, Revision: "1", Kind: pb.EnvironmentTarget_KIND_POD}
	if template.Spec.VM != nil {
		target.Kind = pb.EnvironmentTarget_KIND_KUBEVIRT
	}
	if template.Spec.Firecracker != nil {
		target.Kind = pb.EnvironmentTarget_KIND_FIRECRACKER
	}
	allocate := func(purpose string, layout templatespec.VolumeLayout) *pb.ClaimBinding {
		v, err := c.CreateVolume(ctx, &pb.CreateVolumeRequest{Volume: &pb.DesiredVolume{VolumeUid: uuid.NewString(), ProvisionId: uuid.NewString(), Purpose: purpose, StorageClass: "fast", CapacityBytes: 1 << 30, Layout: string(layout.Type), Filesystem: string(layout.Filesystem)}})
		if err != nil {
			t.Fatal(err)
		}
		return &pb.ClaimBinding{VolumeUid: v.Volume.VolumeUid, ClaimUid: v.Volume.GetPresent().GetUid()}
	}
	launch := &pb.KubernetesLaunch{TemplateUid: template.UID.String(), TemplateName: template.Name, TemplateSpecJson: raw, RuntimeCredentialId: "0123456789abcdef0123456789abcdef", HarnessStore: allocate("HarnessStore", template.Spec.StateVolume.Layout), Bootstrap: "echo launched"}
	if w := template.Spec.WorkspaceVolume; w != nil {
		launch.Workspace = allocate("Workspace", w.Layout)
	}
	req := &pb.CreateEnvironmentRequest{Target: target}
	if _, err := c.CreateEnvironment(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing launch: %v", err)
	}
	req.Launch = launch
	launch.TemplateSpecJson = []byte("{}")
	if _, err := c.CreateEnvironment(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unapproved launch: %v", err)
	}
	launch.TemplateSpecJson = raw
	pin := launch.HarnessStore.ClaimUid
	launch.HarnessStore.ClaimUid = "replaced"
	if _, err := c.CreateEnvironment(ctx, req); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale pin: %v", err)
	}
	launch.HarnessStore.ClaimUid = pin
	if _, err := denied.CreateEnvironment(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong peer: %v", err)
	}
	if _, err := c.CreateEnvironment(ctx, req); err != nil {
		t.Fatal(err)
	}
	if target.Kind == pb.EnvironmentTarget_KIND_POD {
		var pod corev1.Pod
		if err := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: sandboxName}, &pod); err != nil {
			t.Fatal(err)
		}
		if pod.Spec.Containers[0].Image != "worker:v1" || pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey] != launch.RuntimeCredentialId {
			t.Fatalf("unexpected rendered pod: %v", pod.Name)
		}
	}
	stream, err := c.WatchEnvironments(ctx, &pb.WatchEnvironmentsRequest{Targets: []*pb.EnvironmentTarget{target}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	obs := first.Environment.Kubernetes
	uid := obs.PodUid
	if template.Spec.VM != nil {
		uid = obs.VirtualMachineUid
	}
	if uid == "" {
		t.Fatal("missing workload UID")
	}
	if _, err := c.DeleteEnvironment(ctx, &pb.DeleteEnvironmentRequest{Target: target, ExpectedResourceUid: "older"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale deletion: %v", err)
	}
	stop := &pb.SuspendEnvironmentRequest{Target: target, ExpectedResourceUid: uid}
	resume := &pb.ResumeEnvironmentRequest{Target: target, Launch: launch}
	if template.Spec.Firecracker != nil {
		resume.Launch = nil
	}
	if template.Spec.Firecracker != nil || template.Spec.VM != nil {
		resume.ExpectedResourceUid = uid
	}
	if template.Spec.Firecracker != nil {
		if _, err := c.SuspendEnvironment(ctx, stop); status.Code(err) != codes.Unavailable {
			t.Fatalf("await checkpoint: %v", err)
		}
		launcher.state = FirecrackerState{PodUID: uid, Phase: "suspended"}
	}
	if _, err := c.SuspendEnvironment(ctx, stop); err != nil {
		t.Fatal(err)
	}
	get := func() *pb.Environment {
		reply, err := c.GetEnvironment(ctx, &pb.GetEnvironmentRequest{Target: target})
		if err != nil {
			t.Fatal(err)
		}
		return reply.Environment
	}
	suspended := get()
	switch {
	case template.Spec.VM != nil:
		if suspended.Kubernetes.VirtualMachineUid != uid || suspended.Kubernetes.Running {
			t.Fatal(suspended)
		}
	case template.Spec.Firecracker != nil:
		if suspended.Kubernetes.PodUid != uid || suspended.FirecrackerPhase != "suspended" {
			t.Fatal(suspended)
		}
		if _, err := c.ResumeEnvironment(ctx, resume); status.Code(err) != codes.Unavailable {
			t.Fatalf("await thaw: %v", err)
		}
		launcher.state = FirecrackerState{PodUID: uid, Phase: "running"}
	default:
		if suspended.Kubernetes.PodUid != "" {
			t.Fatal(suspended)
		}
	}
	if _, err := c.ResumeEnvironment(ctx, resume); err != nil {
		t.Fatal(err)
	}
	now := get().Kubernetes
	if template.Spec.VM == nil {
		uid = now.PodUid
	}
	if uid == "" {
		t.Fatal("resume did not restore compute")
	}
	if _, err := c.DeleteEnvironment(ctx, &pb.DeleteEnvironmentRequest{Target: target, ExpectedResourceUid: uid}); err != nil {
		t.Fatal(err)
	}
	if gone := get().Kubernetes; gone.PodUid != "" || gone.VirtualMachineUid != "" {
		t.Fatal(gone)
	}
	if template.Spec.VM == nil && template.Spec.Firecracker == nil {
		testProvisionedVolume(t, ctx, c)
	}
}

func testProvisionedVolume(t *testing.T, ctx context.Context, c pb.ProvisioningServiceClient) {
	id := uuid.NewString()
	req := &pb.CreateVolumeRequest{Volume: &pb.DesiredVolume{VolumeUid: id, ProvisionId: uuid.NewString(), Purpose: "Workspace", StorageClass: "fast", CapacityBytes: 1 << 30, Layout: "DirectoryTree"}}
	v, err := c.CreateVolume(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	pin := v.Volume.GetPresent().GetUid()
	again, err := c.CreateVolume(ctx, req)
	if err != nil || pin == "" || again.GetVolume().GetPresent().GetUid() != pin {
		t.Fatalf("lost reply: %v, %v", again, err)
	}
	stream, err := c.WatchVolumes(ctx, &pb.WatchVolumesRequest{VolumeUids: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || first.GetVolume().GetPresent().GetUid() != pin {
		t.Fatalf("watch: %v, %v", first, err)
	}
	if _, err := c.DeleteVolume(ctx, &pb.DeleteVolumeRequest{VolumeUid: id, ExpectedClaimUid: "stale"}); err == nil {
		t.Fatal("accepted stale claim")
	}
	if _, err := c.DeleteVolume(ctx, &pb.DeleteVolumeRequest{VolumeUid: id, ExpectedClaimUid: pin}); err != nil {
		t.Fatal(err)
	}
	gone, err := c.GetVolume(ctx, &pb.GetVolumeRequest{VolumeUid: id})
	if err != nil || gone.GetVolume().GetMissing() == nil {
		t.Fatalf("after delete: %v %v", gone, err)
	}
}
