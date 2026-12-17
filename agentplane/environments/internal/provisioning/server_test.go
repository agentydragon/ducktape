package provisioning

import (
	"context"
	"os"
	"testing"
	"time"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	inventory "github.com/agentydragon/ducktape/agentplane/environments/provisioning"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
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

func TestScopedInventory(t *testing.T) {
	store, db := recordstoretesting.Listening(t)
	// Stand-in test identities, no production grants.
	const caller = peertls.ActionsURI
	rule, err := auth.Services([]string{caller})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{pb.ProvisioningService_WatchInventory_FullMethodName: rule}
	server := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.HistoryIngressURI, methods, func(g *grpc.Server) {
		pb.RegisterProvisioningServiceServer(g, &Server{Records: store, Namespace: "managed", Caller: caller})
	}, caller, peertls.SessionDispatcherURI)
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
