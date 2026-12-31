package volume

import (
	"context"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	volumepb "github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type fakeService struct {
	got       *pb.Volume
	gets      []string
	creates   []*pb.CreateVolumeRequest
	createErr error
}

func (s *fakeService) GetVolume(_ context.Context, r *pb.GetVolumeRequest, _ ...grpc.CallOption) (*pb.GetVolumeResponse, error) {
	s.gets = append(s.gets, r.GetUid())
	if s.got == nil {
		return nil, status.Error(codes.NotFound, "test Volume does not exist")
	}
	return &pb.GetVolumeResponse{Volume: s.got}, nil
}

func (s *fakeService) CreateVolume(_ context.Context, r *pb.CreateVolumeRequest, _ ...grpc.CallOption) (*pb.CreateVolumeResponse, error) {
	s.creates = append(s.creates, r)
	if s.got == nil {
		s.got = &pb.Volume{
			Uid: r.Uid, PoolUid: r.PoolUid, IdentityUid: r.IdentityUid, CapacityBytes: r.CapacityBytes, Purpose: r.Purpose, Layout: r.Layout,
			Backing: &pb.Volume_Kubernetes{Kubernetes: &pb.KubernetesVolumeBacking{
				State: pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PROVISIONING,
			}},
		}
	}
	return &pb.CreateVolumeResponse{Volume: s.got}, s.createErr
}

func declaration() *v1alpha1.Volume {
	return &v1alpha1.Volume{Spec: v1alpha1.VolumeSpec{ForProvider: v1alpha1.VolumeParameters{
		UID: "4c9af55c-3d8b-409f-8237-47bffd8789ae", PoolUID: "d1c6bee8-8d88-427c-baa4-c4ae18cdb402",
		IdentityUID: "90496b19-a4aa-41db-a9bb-bef01c63f9a5", CapacityBytes: 1 << 30, Purpose: "HarnessStore", Layout: "DirectoryTree",
	}}}
}

func TestRetainedVolumeCreateRetryAndReapply(t *testing.T) {
	want := &pb.CreateVolumeRequest{
		Uid: "4c9af55c-3d8b-409f-8237-47bffd8789ae", PoolUid: "d1c6bee8-8d88-427c-baa4-c4ae18cdb402",
		IdentityUid: "90496b19-a4aa-41db-a9bb-bef01c63f9a5", CapacityBytes: 1 << 30,
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
	}
	cr := declaration()
	s := &fakeService{createErr: status.Error(codes.Unavailable, "test claim allocation unconfirmed")}
	e := external{s}
	if result, err := e.Observe(t.Context(), cr); err != nil || result.ResourceExists {
		t.Fatalf("observe before create = %+v, %v", result, err)
	}
	if _, err := e.Create(t.Context(), cr); status.Code(err) != codes.Unavailable {
		t.Fatalf("create = %v, want Unavailable", err)
	}

	// The record exists; claim allocation needs an exact retry.
	if result, err := e.Observe(t.Context(), cr); err != nil || result.ResourceExists {
		t.Fatalf("observe before retry = %+v, %v", result, err)
	}
	s.createErr = nil
	if _, err := e.Create(t.Context(), cr); err != nil {
		t.Fatal(err)
	}
	for i, got := range s.creates {
		if !proto.Equal(got, want) {
			t.Errorf("create %d = %v, want %v", i, got, want)
		}
	}
	if len(s.creates) != 2 {
		t.Fatalf("got %d CreateVolume calls, want 2", len(s.creates))
	}

	s.got.GetKubernetes().ClaimUid = "test-claim-uid"
	s.got.GetKubernetes().State = pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PENDING
	reapplied := declaration()
	if result, err := e.Observe(t.Context(), reapplied); err != nil || !result.ResourceExists || !result.ResourceUpToDate {
		t.Fatalf("reapplied observation = %+v, %v", result, err)
	}
	if reapplied.Status.AtProvider.UID != want.Uid || reapplied.GetCondition("Ready").Status != "True" {
		t.Fatalf("reapplied status = %+v; a pinned Pending claim should be ready to attach", reapplied.Status)
	}

	reapplied.DeletionTimestamp = &metav1.Time{Time: metav1.Now().Time}
	gets := len(s.gets)
	if result, err := e.Observe(t.Context(), reapplied); err != nil || result.ResourceExists {
		t.Fatalf("deletion observation = %+v, %v", result, err)
	}
	if len(s.gets) != gets || len(s.creates) != 2 {
		t.Fatal("deleting the declaration called EnvironmentService")
	}
}

func TestVolumeReportsDriftAndLostClaim(t *testing.T) {
	cr := declaration()
	s := new(fakeService)
	e := external{s}
	if _, err := e.Create(t.Context(), cr); err != nil {
		t.Fatal(err)
	}
	originalOwner := s.got.IdentityUid
	s.got.IdentityUid = "aa576874-2fbc-402d-909d-c43459534285"
	if _, err := e.Observe(t.Context(), cr); err == nil {
		t.Fatal("the Volume changed owner without a reconciliation error")
	}
	if cr.Status.AtProvider.UID != "" || len(s.creates) != 1 {
		t.Fatal("the controller adopted or tried to change a conflicting Volume")
	}

	s.got.IdentityUid = originalOwner
	s.got.GetKubernetes().ClaimUid = "test-claim-uid"
	s.got.GetKubernetes().State = pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING
	if result, err := e.Observe(t.Context(), cr); err != nil || !result.ResourceExists || !result.ResourceUpToDate {
		t.Fatalf("missing claim observation = %+v, %v; must not reallocate a pinned claim", result, err)
	}
	if cr.GetCondition("Ready").Status != "False" {
		t.Fatalf("missing claim reported ready: %+v", cr.Status)
	}
	s.got = nil
	if _, err := e.Observe(t.Context(), cr); status.Code(err) != codes.NotFound {
		t.Fatalf("a previously observed Volume disappeared: %v, want NotFound", err)
	}
}
