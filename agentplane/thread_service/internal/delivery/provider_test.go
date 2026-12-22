package delivery

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	notificationspb "github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	pgtest "github.com/agentydragon/ducktape/agentplane/testing/postgres"
	threadpb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/thread_service/migrations"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

var database *pgtest.Database

func TestMain(m *testing.M) { os.Exit(pgtest.RunIntegrationTests(m.Run, migrations.Up, &database)) }

type receiver struct {
	pb.SessionDispatcherClient
	seen []*pb.DeliverProviderObservationRequest
}

var lost = errors.New("receipt lost")

func (r *receiver) DeliverProviderObservation(_ context.Context, req *pb.DeliverProviderObservationRequest, _ ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	r.seen = append(r.seen, proto.CloneOf(req))
	if len(r.seen) == 1 {
		return nil, lost
	}
	return &pb.DeliverProviderObservationResponse{Deliveries: []*pb.ProviderDelivery{{SubscriptionId: req.SubscriptionIds[0], Cursor: 7, Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED}}}, nil
}

func TestReplay(t *testing.T) {
	ctx := t.Context()
	db, err := postgres.Open(ctx, database.URL, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := store.New(db)
	id := uuid.NewString()
	agent := &identitypb.Identity{Name: "coder", Uid: "1"}
	if _, err := s.Create(ctx, &threadpb.CreateThreadRequest{ThreadId: id, Agent: agent}); err != nil {
		t.Fatal(err)
	}
	op := store.Participant{Operator: true}
	m, err := s.Write(ctx, op, store.Mutation{ThreadID: id, Key: "one", Body: "private text"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write(ctx, store.Participant{Agent: agent}, store.Mutation{ThreadID: id, Key: "own", Body: "reply"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write(ctx, op, store.Mutation{ThreadID: id, Key: "edit", MessageID: m.MessageId, Expected: 1, Body: "private correction"}); err != nil {
		t.Fatal(err)
	}

	src, err := proto.Marshal(&notificationspb.Source{Provider: &notificationspb.Source_Threads{Threads: &notificationspb.ThreadSource{ThreadId: id}}})
	if err != nil {
		t.Fatal(err)
	}
	r := new(receiver)
	w := &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), Identity: agent, SourceSpec: src, Accepted: true}
	run := func() error {
		p := Provider{DB: db, Client: notificationprovider.Client{Dispatcher: r}}
		return p.Client.Reconcile(ctx, "threads", w, p.prepare)
	}
	if err := run(); !errors.Is(err, lost) {
		t.Fatalf("delivery: %v", err)
	}
	for range 2 {
		if err := run(); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.seen) != 3 || !proto.Equal(r.seen[0], r.seen[1]) || r.seen[2].SourceEventKey != "thread:"+id+":3" || !bytes.Contains(r.seen[2].Payload, []byte("message_edited")) || bytes.Contains(r.seen[2].Payload, []byte("private")) {
		t.Fatalf("observations: %v", r.seen)
	}
	if err := s.Revoke(ctx, &threadpb.RevokeParticipantRequest{ThreadId: id, Agent: agent}); err != nil {
		t.Fatal(err)
	}
	if err := run(); !errors.Is(err, notificationprovider.ErrDenied) {
		t.Fatalf("revoked: %v", err)
	}
}
