package provisioning

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	inventory "github.com/agentydragon/ducktape/agentplane/environments/provisioning"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(m.Run))
}

func serve(t *testing.T) (*grpcmethods.TLSServer, *recordstore.Store, *sql.DB) {
	store, db := recordstoretesting.Listening(t)
	// Stand-in test identities, no production grants.
	const caller = peertls.ActionsURI
	rule, err := auth.Services([]string{caller})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{pb.ProvisioningService_WatchInventory_FullMethodName: rule, pb.ProvisioningService_ReportPVC_FullMethodName: rule, pb.ProvisioningService_WatchDesiredVolumes_FullMethodName: rule}
	server := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.HistoryIngressURI, methods, func(g *grpc.Server) {
		pb.RegisterProvisioningServiceServer(g, &Server{Records: store, VolumeRefresh: 50 * time.Millisecond, Namespace: "managed", Caller: caller})
	}, caller, peertls.SessionDispatcherURI)
	return server, store, db
}

func TestScopedInventory(t *testing.T) {
	const caller = peertls.ActionsURI
	server, _, db := serve(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	open := func(uri string) grpc.ServerStreamingClient[pb.WatchInventoryResponse] {
		conn := grpcmethods.AsCaller(server, uri)
		stream, err := pb.NewProvisioningServiceClient(conn).WatchInventory(ctx, &pb.WatchInventoryRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	if _, err := inventory.ReadSnapshot(open(peertls.SessionDispatcherURI)); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unexpected peer: %v", err)
	}
	if _, err := inventory.ReadSnapshot(open("")); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("anonymous: %v", err)
	}
	row := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: "other"}}
	recordstoretesting.Record(t, db, row)
	stream := open(caller)
	if items, err := inventory.ReadSnapshot(stream); err != nil || len(items) != 0 {
		t.Fatalf("namespace leak: %v, %v", items, err)
	}
	row = &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: "managed"}}
	row.Spec.HarnessStoreUID = uuid.NewString()
	row.Spec.Running = true
	recordstoretesting.Record(t, db, row)
	items, err := inventory.ReadSnapshot(stream)
	got := items[string(row.UID)]
	if err != nil || len(items) != 1 || got.GetHarnessStoreUid() != row.Spec.HarnessStoreUID || !got.GetRunningRequested() {
		t.Fatalf("created: %v, %v", items, err)
	}
	recordstoretesting.Forget(t, db, types.NamespacedName{Namespace: row.Namespace, Name: row.Name})
	if items, err := inventory.ReadSnapshot(stream); err != nil || len(items) != 0 {
		t.Fatalf("removed: %v, %v", items, err)
	}
}

func TestUnattachedVolumeAndPVCReplacement(t *testing.T) {
	server, store, _ := serve(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := pb.NewProvisioningServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	stream, err := client.WatchDesiredVolumes(ctx, &pb.WatchDesiredVolumesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := stream.Recv(); err != nil || first.GetComplete() == nil {
		t.Fatalf("initial: %v %v", first, err)
	}
	v := recordstore.Volume{UID: uuid.New(), Purpose: recordstore.Workspace, Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}, CapacityBytes: 1 << 30, StorageClass: "fast"}
	if _, err := store.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}
	next := func(previous string) *pb.DesiredVolume {
		for {
			frame, err := stream.Recv()
			if err != nil {
				t.Fatal(err)
			}
			if item := frame.GetVolume(); item != nil && item.Revision != previous {
				if item.VolumeUid != v.UID.String() || item.CapacityBytes != v.CapacityBytes {
					t.Fatal(item)
				}
				end, err := stream.Recv()
				if err != nil || end.GetComplete() == nil {
					t.Fatalf("end: %v %v", end, err)
				}
				return item
			}
		}
	}
	initial := next("")
	pin := recordstore.ClaimPin{Namespace: "managed", Name: "volume-" + v.UID.String(), UID: "original"}
	if err := store.PinClaim(ctx, v.UID, pin); err != nil {
		t.Fatal(err)
	}
	r := &pb.ReportPVCRequest{VolumeUid: initial.VolumeUid, Revision: initial.Revision, ClaimName: initial.ClaimName, ClaimNamespace: initial.ClaimNamespace, Observation: &pb.ReportPVCRequest_Present{Present: &pb.ObservedPVC{Uid: "replacement", Phase: pb.ObservedPVC_PHASE_BOUND}}}
	stale := func() {
		if _, err := client.ReportPVC(ctx, r); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("stale report: %v", err)
		}
	}
	stale()
	pinned := next(initial.Revision)
	r.Revision = pinned.Revision
	check := func(want pb.ReportPVCResponse_Comparison) {
		result, err := client.ReportPVC(ctx, r)
		if err != nil || result.GetComparison() != want {
			t.Fatalf("report: %v %v want %v", result, err, want)
		}
	}
	check(pb.ReportPVCResponse_COMPARISON_REPLACED)
	r.GetPresent().Uid = pin.UID
	check(pb.ReportPVCResponse_COMPARISON_MATCH)
	r.Observation = &pb.ReportPVCRequest_Missing{Missing: &pb.PVCNotFound{}}
	check(pb.ReportPVCResponse_COMPARISON_MISSING)
	if err := store.BeginVolumeDeletion(ctx, v.UID); err != nil {
		t.Fatal(err)
	}
	stale()
	if last := next(pinned.Revision); !last.Deleting || last.PinnedClaimUid != pin.UID {
		t.Fatalf("lost pin: %v", last)
	}
}
