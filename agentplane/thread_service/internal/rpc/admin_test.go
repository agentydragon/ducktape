package rpc

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/store"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestThreadsAdminActionReadsButDoesNotAuthorForeignThread(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := postgres.Open(ctx, database.URL, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin := auth.Identity{Name: "test-threads-admin", UID: uuid.NewString()}
	other := auth.Identity{Name: "test-threads-caller", UID: uuid.NewString()}
	ids := identities{admin.Name: admin.UID, other.Name: other.UID}
	methods, err := Methods(workload{}, ids, &delegationconfig.ServiceDelegation{
		Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: new(peertls.ActionsURI)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var granted atomic.Bool
	granted.Store(true)
	server := grpcmethods.ServeTLS(t, peertls.ThreadsURI, methods, func(g *grpc.Server) {
		pb.RegisterThreadServiceServer(g, &Service{
			Store: store.New(db, ids.lookupUID), Timeout: 5 * time.Second,
			ActionAdmin: func(id auth.Identity) bool { return id.UID == admin.UID && granted.Load() },
		})
	}, peertls.AppURI, peertls.ActionsURI)
	app := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, peertls.AppURI))
	actions := pb.NewThreadServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	asAdmin := grpcmethods.WithActionDelegation(t, ctx, admin)
	asOther := grpcmethods.WithActionDelegation(t, ctx, other)
	threadID := uuid.NewString()
	if _, err := app.CreateThread(ctx, &pb.CreateThreadRequest{ThreadId: threadID}); err != nil {
		t.Fatal(err)
	}
	post := &pb.PostThreadMessageRequest{ThreadId: threadID, IdempotencyKey: "test-message", Body: "test operator note"}
	note, err := app.PostThreadMessage(ctx, post)
	if err != nil {
		t.Fatal(err)
	}
	read := &pb.ReadThreadMessageRequest{ThreadId: threadID, MessageId: note.GetMessage().GetMessageId()}
	if got, err := actions.ReadThreadMessage(asAdmin, read); err != nil || got.GetMessage().GetBody() != post.GetBody() {
		t.Fatalf("admin reading other Thread: %v, %v", got, err)
	}
	if _, err := actions.ReadThreadMessage(asOther, read); status.Code(err) != codes.NotFound {
		t.Fatalf("ungranted delegated reader: %v", err)
	}
	post.IdempotencyKey = "test-admin-post"
	if _, err := actions.PostThreadMessage(asAdmin, post); status.Code(err) != codes.NotFound {
		t.Fatalf("admin Action wrote a Thread it did not belong to: %v", err)
	}
	granted.Store(false)
	if _, err := actions.ReadThreadMessage(asAdmin, read); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked admin reader: %v", err)
	}
}
