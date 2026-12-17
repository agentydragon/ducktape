package sandboxcontroller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/volumebacking"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning"
	"github.com/agentydragon/ducktape/agentplane/environments/provisioning/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Provisioner implements the infrastructure part of reconciliation. The caller
// must have completed admission and, before a stop, the Runtime shutdown barrier.
// Supply an uncached Kubernetes client. Only one control plane is authorized.
type Provisioner struct {
	pb.UnimplementedProvisioningServiceServer
	Objects           client.Client
	Namespace, Caller string
	Refresh           time.Duration
	Firecracker       FirecrackerStatusReader
	// Approved template bytes by UID; no per-Environment state.
	ApprovedTemplates map[string][sha256.Size]byte
}

func (p *Provisioner) authorize(ctx context.Context) error {
	a, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	peer, ok := a.(auth.ServiceAdmission)
	if !ok || p.Caller == "" || peer.Caller.SPIFFEID != p.Caller || p.Namespace == "" {
		return status.Error(codes.PermissionDenied, "control plane required")
	}
	return nil
}

func (p *Provisioner) target(ctx context.Context, t *pb.EnvironmentTarget) (*sandboxapi.Sandbox, error) {
	if err := p.authorize(ctx); err != nil {
		return nil, err
	}
	if !validUID(t.GetEnvironmentUid()) || t.Name == "" || t.Revision == "" || (t.Kind != pb.EnvironmentTarget_KIND_POD && t.Kind != pb.EnvironmentTarget_KIND_KUBEVIRT && t.Kind != pb.EnvironmentTarget_KIND_FIRECRACKER) {
		return nil, status.Error(codes.InvalidArgument, "exact Environment target required")
	}
	return &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: t.Name, Namespace: p.Namespace, UID: types.UID(t.EnvironmentUid)}}, nil
}

func (p *Provisioner) GetEnvironment(ctx context.Context, req *pb.GetEnvironmentRequest) (*pb.GetEnvironmentResponse, error) {
	t := req.GetTarget()
	sb, err := p.target(ctx, t)
	if err != nil {
		return nil, err
	}
	observed, err := kubeobserve.ObserveWorkload(ctx, p.Objects, p.Namespace, t.Name, t.EnvironmentUid, t.Kind == pb.EnvironmentTarget_KIND_KUBEVIRT)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "workload observation failed")
	}
	env := &pb.Environment{Target: t, Kubernetes: observed}
	if t.Kind == pb.EnvironmentTarget_KIND_FIRECRACKER && observed.GetPodUid() != "" && p.Firecracker != nil {
		var pod corev1.Pod
		if err := p.Objects.Get(ctx, client.ObjectKeyFromObject(sb), &pod); err != nil || string(pod.UID) != observed.GetPodUid() {
			return nil, status.Error(codes.Aborted, "launcher changed")
		}
		state, err := p.Firecracker.Read(ctx, &pod)
		if err == nil && state.PodUID == string(pod.UID) {
			env.FirecrackerPhase = state.Phase
		}
	}
	return &pb.GetEnvironmentResponse{Environment: env}, nil
}

func (p *Provisioner) controller() *Reconciler {
	return &Reconciler{Client: p.Objects, Objects: p.Objects, Namespace: p.Namespace, FirecrackerStatus: p.Firecracker, States: NewRuntimeStates(nil, time.Now)}
}

func (p *Provisioner) claim(ctx context.Context, b *pb.ClaimBinding, layout templatespec.VolumeLayout) (string, error) {
	if !validUID(b.GetVolumeUid()) || b.ClaimUid == "" {
		return "", status.Error(codes.InvalidArgument, "storage pin required")
	}
	var pvc corev1.PersistentVolumeClaim
	key := client.ObjectKey{Namespace: p.Namespace, Name: "volume-" + b.VolumeUid}
	if err := p.Objects.Get(ctx, key, &pvc); err != nil {
		return "", status.Error(codes.FailedPrecondition, "cannot verify claim")
	}
	if blocked := checkAttachedClaim(&pvc, b.ClaimUid, layout); blocked != nil {
		return "", status.Error(codes.FailedPrecondition, blocked.message)
	}
	return pvc.Name, nil
}

func (p *Provisioner) start(ctx context.Context, sb *sandboxapi.Sandbox, t *pb.EnvironmentTarget, l *pb.KubernetesLaunch, vm *kubevirtv1.VirtualMachine) error {
	if !validUID(l.GetTemplateUid()) || l.TemplateName == "" || !runtimecredentials.ValidID(l.RuntimeCredentialId) {
		return status.Error(codes.InvalidArgument, "launch template and credential required")
	}
	if digest, ok := p.ApprovedTemplates[l.TemplateUid]; !ok || digest != sha256.Sum256(l.TemplateSpecJson) {
		return status.Error(codes.PermissionDenied, "template not approved")
	}
	template := &recordstore.Template{UID: uuid.MustParse(l.TemplateUid), Name: l.TemplateName}
	dec := json.NewDecoder(bytes.NewReader(l.TemplateSpecJson))
	dec.DisallowUnknownFields()
	spec := &template.Spec
	if !json.Valid(l.TemplateSpecJson) || dec.Decode(spec) != nil || templatespec.ValidateTemplateSpec(spec) != nil || (spec.VM != nil) != (t.Kind == pb.EnvironmentTarget_KIND_KUBEVIRT) || (spec.Firecracker != nil) != (t.Kind == pb.EnvironmentTarget_KIND_FIRECRACKER) || (spec.WorkspaceVolume != nil) != (l.Workspace != nil) {
		return status.Error(codes.InvalidArgument, "invalid template or target mismatch")
	}
	sb.Spec.TemplateUID = l.TemplateUid
	sb.Spec.Bootstrap = l.Bootstrap
	sb.Spec.ScopeRuntimeState = l.ScopeRuntimeState
	name, err := p.claim(ctx, l.HarnessStore, spec.StateVolume.Layout)
	if err != nil {
		return err
	}
	sb.Spec.HarnessStoreUID = l.HarnessStore.VolumeUid
	sb.Status.Volumes = &sandboxapi.SandboxVolumes{State: &sandboxapi.StateBinding{Name: name, UID: l.HarnessStore.ClaimUid, Layout: spec.StateVolume.Layout}}
	if w := l.Workspace; w != nil {
		if w.VolumeUid == sb.Spec.HarnessStoreUID {
			return status.Error(codes.InvalidArgument, "distinct workspace required")
		}
		name, err := p.claim(ctx, w, spec.WorkspaceVolume.Layout)
		if err != nil {
			return err
		}
		sb.Spec.WorkspaceVolumeUID = w.VolumeUid
		sb.Status.Volumes.Workspace = &sandboxapi.WorkspaceBinding{Name: name, UID: w.ClaimUid, Layout: spec.WorkspaceVolume.Layout}
	}
	if blocked, err := p.controller().ensureLaunch(ctx, sb); err != nil {
		return err
	} else if blocked != nil {
		return status.Error(codes.FailedPrecondition, blocked.message)
	}
	credential := requester.Issued{ID: l.RuntimeCredentialId, SecretName: "svid-" + sb.Name + "-" + l.RuntimeCredentialId}
	if t.Kind == pb.EnvironmentTarget_KIND_KUBEVIRT {
		_, blocked, err := p.controller().startVM(ctx, sb, workload{vm: vm, credential: credential}, template)
		if err != nil {
			return err
		}
		if blocked != nil {
			return status.Error(codes.FailedPrecondition, blocked.message)
		}
		return nil
	}
	pod, blocked := render(sb, template, credential)
	if blocked != nil {
		return status.Error(codes.FailedPrecondition, blocked.message)
	}
	if err := p.Objects.Create(ctx, pod); apierrors.IsAlreadyExists(err) {
		return status.Error(codes.AlreadyExists, "Pod already exists; observe before retrying")
	} else {
		return err
	}
}

func (p *Provisioner) CreateEnvironment(ctx context.Context, r *pb.CreateEnvironmentRequest) (*pb.CreateEnvironmentResponse, error) {
	t := r.GetTarget()
	sb, err := p.target(ctx, t)
	if err != nil {
		return nil, err
	}
	if err := p.start(ctx, sb, t, r.Launch, nil); err != nil {
		return nil, err
	}
	return &pb.CreateEnvironmentResponse{}, nil
}

func (p *Provisioner) existing(ctx context.Context, sb *sandboxapi.Sandbox, t *pb.EnvironmentTarget, uid string) (client.Object, error) {
	var obj client.Object = &corev1.Pod{}
	if t.Kind == pb.EnvironmentTarget_KIND_KUBEVIRT {
		obj = &kubevirtv1.VirtualMachine{}
	}
	if err := p.Objects.Get(ctx, client.ObjectKeyFromObject(sb), obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, status.Error(codes.NotFound, "workload missing")
		}
		return nil, err
	}
	if uid == "" || string(obj.GetUID()) != uid || !ownedBy(obj, sb) {
		return nil, status.Error(codes.FailedPrecondition, "workload replaced")
	}
	if pod, ok := obj.(*corev1.Pod); ok && isFirecrackerPod(pod) != (t.Kind == pb.EnvironmentTarget_KIND_FIRECRACKER) {
		return nil, status.Error(codes.FailedPrecondition, "launcher kind mismatch")
	}
	return obj, nil
}

func (p *Provisioner) SuspendEnvironment(ctx context.Context, r *pb.SuspendEnvironmentRequest) (*pb.SuspendEnvironmentResponse, error) {
	t := r.GetTarget()
	sb, err := p.target(ctx, t)
	if err != nil {
		return nil, err
	}
	obj, err := p.existing(ctx, sb, t, r.ExpectedResourceUid)
	if err != nil {
		return nil, err
	}
	c := p.controller()
	switch o := obj.(type) {
	case *kubevirtv1.VirtualMachine:
		err = c.haltVM(ctx, o)
	case *corev1.Pod:
		if isFirecrackerPod(o) {
			err = p.checkpoint(ctx, c, sb, o, false)
		} else {
			err = c.deleteIfLive(ctx, o)
		}
	}
	if err != nil {
		return nil, err
	}
	return &pb.SuspendEnvironmentResponse{}, nil
}

func (p *Provisioner) checkpoint(ctx context.Context, c *Reconciler, sb *sandboxapi.Sandbox, pod *corev1.Pod, running bool) error {
	if !isFirecrackerPod(pod) || p.Firecracker == nil {
		return status.Error(codes.FailedPrecondition, "launcher unavailable")
	}
	blocked, err := c.convergeFirecrackerIntent(ctx, sb, pod, running)
	if err != nil {
		return err
	}
	if blocked != nil && blocked.reason != "Stopped" {
		return status.Error(codes.Unavailable, blocked.message)
	}
	return nil
}

func (p *Provisioner) ResumeEnvironment(ctx context.Context, r *pb.ResumeEnvironmentRequest) (*pb.ResumeEnvironmentResponse, error) {
	t := r.GetTarget()
	sb, err := p.target(ctx, t)
	if err != nil {
		return nil, err
	}
	if t.Kind == pb.EnvironmentTarget_KIND_POD {
		if r.ExpectedResourceUid != "" {
			return nil, status.Error(codes.InvalidArgument, "resume creates a new Pod")
		}
		err = p.start(ctx, sb, t, r.Launch, nil)
	} else {
		obj, e := p.existing(ctx, sb, t, r.ExpectedResourceUid)
		if e != nil {
			return nil, e
		}
		switch o := obj.(type) {
		case *kubevirtv1.VirtualMachine:
			if runtimecredentials.VMRunning(o) || o.DeletionTimestamp != nil {
				return nil, status.Error(codes.FailedPrecondition, "VM not halted")
			}
			var instance kubevirtv1.VirtualMachineInstance
			if get := p.Objects.Get(ctx, client.ObjectKeyFromObject(o), &instance); !apierrors.IsNotFound(get) {
				return nil, status.Error(codes.FailedPrecondition, "VMI removal unconfirmed")
			}
			err = p.start(ctx, sb, t, r.Launch, o)
		case *corev1.Pod:
			if r.Launch != nil {
				return nil, status.Error(codes.InvalidArgument, "thaw uses retained launch")
			}
			err = p.checkpoint(ctx, p.controller(), sb, o, true)
		}
	}
	if err != nil {
		return nil, err
	}
	return &pb.ResumeEnvironmentResponse{}, nil
}

func (p *Provisioner) DeleteEnvironment(ctx context.Context, r *pb.DeleteEnvironmentRequest) (*pb.DeleteEnvironmentResponse, error) {
	t := r.GetTarget()
	sb, err := p.target(ctx, t)
	if err != nil {
		return nil, err
	}
	obj, err := p.existing(ctx, sb, t, r.ExpectedResourceUid)
	if status.Code(err) == codes.NotFound {
		return &pb.DeleteEnvironmentResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := p.controller().deleteIfLive(ctx, obj); err != nil {
		return nil, err
	}
	return &pb.DeleteEnvironmentResponse{}, nil
}

func (p *Provisioner) CreateVolume(ctx context.Context, r *pb.CreateVolumeRequest) (*pb.CreateVolumeResponse, error) {
	if err := p.authorize(ctx); err != nil {
		return nil, err
	}
	v := r.GetVolume()
	if !validUID(v.GetVolumeUid()) {
		return nil, status.Error(codes.InvalidArgument, "invalid Volume UID")
	}
	volume, err := volumebacking.Create(ctx, p.Objects, p.Namespace, v)
	if err != nil {
		return nil, err
	}
	return &pb.CreateVolumeResponse{Volume: volume}, nil
}

func validUID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func (p *Provisioner) GetVolume(ctx context.Context, r *pb.GetVolumeRequest) (*pb.GetVolumeResponse, error) {
	if err := p.authorize(ctx); err != nil {
		return nil, err
	}
	if !validUID(r.GetVolumeUid()) {
		return nil, status.Error(codes.InvalidArgument, "invalid Volume UID")
	}
	v, err := volumebacking.Get(ctx, p.Objects, p.Namespace, r.VolumeUid)
	if err != nil {
		return nil, err
	}
	return &pb.GetVolumeResponse{Volume: v}, nil
}

func (p *Provisioner) DeleteVolume(ctx context.Context, r *pb.DeleteVolumeRequest) (*pb.DeleteVolumeResponse, error) {
	if err := p.authorize(ctx); err != nil {
		return nil, err
	}
	if !validUID(r.GetVolumeUid()) || r.GetExpectedClaimUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Volume and claim UID required")
	}
	if err := volumebacking.Delete(ctx, p.Objects, p.Namespace, r.VolumeUid, r.ExpectedClaimUid); err != nil {
		return nil, err
	}
	return &pb.DeleteVolumeResponse{}, nil
}

// A watch produces an initial observation for every requested target and
// refreshes until cancellation. No partial scan is a deletion signal.
func watchResources[T any](ctx context.Context, p *Provisioner, targets []T, publish func(T) error) error {
	if err := p.authorize(ctx); err != nil {
		return err
	}
	if len(targets) == 0 {
		return status.Error(codes.InvalidArgument, "empty watch")
	}
	if p.Refresh <= 0 {
		return status.Error(codes.FailedPrecondition, "refresh not configured")
	}
	for {
		for _, t := range targets {
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			if err := publish(t); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.Refresh):
		}
	}
}

func (p *Provisioner) WatchEnvironments(r *pb.WatchEnvironmentsRequest, s grpc.ServerStreamingServer[pb.WatchEnvironmentsResponse]) error {
	return watchResources(s.Context(), p, r.GetTargets(), func(t *pb.EnvironmentTarget) error {
		reply, err := p.GetEnvironment(s.Context(), &pb.GetEnvironmentRequest{Target: t})
		if err != nil {
			return err
		}
		return s.Send(&pb.WatchEnvironmentsResponse{Environment: reply.Environment})
	})
}

func (p *Provisioner) WatchVolumes(r *pb.WatchVolumesRequest, s grpc.ServerStreamingServer[pb.WatchVolumesResponse]) error {
	return watchResources(s.Context(), p, r.GetVolumeUids(), func(uid string) error {
		reply, err := p.GetVolume(s.Context(), &pb.GetVolumeRequest{VolumeUid: uid})
		if err != nil {
			return err
		}
		return s.Send(&pb.WatchVolumesResponse{Volume: reply.Volume})
	})
}
