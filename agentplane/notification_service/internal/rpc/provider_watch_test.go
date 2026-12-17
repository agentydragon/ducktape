package rpc

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	pb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// followDispatcherWatch has the provider accept and follow a new Dispatcher watch of an Action request.
func (s testServer) followDispatcherWatch(t *testing.T) string {
	t.Helper()
	data, err := proto.Marshal(createRequest("dispatcher-watch").Source)
	if err != nil {
		t.Fatal(err)
	}
	c := &watchClient{watch: &dispatcherpb.ProviderSubscription{SubscriptionId: uuid.NewString(), Identity: s.identity, SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}}
	if err := scanProvider(t.Context(), s.notifications, c, "actions"); err != nil {
		t.Fatal(err)
	}
	return c.watch.SubscriptionId
}

func TestOperatorFollowsDispatcherWatchStatusByID(t *testing.T) {
	s := newServer(t)
	legacy := s.subscribe(t, "legacy")
	watch := s.followDispatcherWatch(t)
	stream, err := s.operator.WatchProviderSubscriptionStatus(callContext(t), &pb.WatchProviderSubscriptionStatusRequest{
		SubscriptionIds: []string{watch, legacy.GetId(), uuid.NewString()},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	shown := first.GetSnapshot().GetSubscriptions()
	if len(shown) != 1 || shown[0].GetId() != watch || shown[0].GetSource().GetActions() == nil {
		t.Fatalf("snapshot = %v, want only the Dispatcher watch", first)
	}
	if shown[0].GetSessionId() != "" || shown[0].IdempotencyKey != nil || shown[0].Version != nil || shown[0].GetExpiresAt() != nil {
		t.Fatalf("snapshot exposes provider scheduling fields: %v", shown[0])
	}
	postgres.Exec(t, s.db, `UPDATE subscription SET last_success_at = now() WHERE id = $1`, watch)
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if upserted := frame.GetDelta().GetUpserted(); len(upserted) != 1 || upserted[0].GetId() != watch || upserted[0].GetLastSuccessAt() == nil {
		t.Fatalf("next frame = %v, want the watch's new last success", frame)
	}
}

func TestProviderStatusWatchAdmitsOnlyOperatorReaders(t *testing.T) {
	s := newServer(t)
	watch := s.followDispatcherWatch(t)
	for name, caller := range map[string]struct {
		client pb.NotificationsClient
		want   codes.Code
	}{
		// A service-only rule refuses a workload SVID as unauthenticated.
		"Identity running the watch": {s.owner, codes.Unauthenticated},
		"ungranted service":          {s.newClient(t, peertls.ActionsURI), codes.PermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			stream, err := caller.client.WatchProviderSubscriptionStatus(callContext(t), &pb.WatchProviderSubscriptionStatusRequest{SubscriptionIds: []string{watch}})
			if err == nil {
				_, err = stream.Recv()
			}
			requireCode(t, err, caller.want)
		})
	}
}

func TestProviderStatusWatchRejectsMalformedIDSets(t *testing.T) {
	s := newServer(t)
	id := uuid.NewString()
	tooMany := make([]string, maxProviderWatchIDs+1)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	for name, ids := range map[string][]string{
		"empty": nil, "too many": tooMany, "not a UUID": {"not-a-uuid"}, "repeated": {id, id},
	} {
		t.Run(name, func(t *testing.T) {
			stream, err := s.operator.WatchProviderSubscriptionStatus(callContext(t), &pb.WatchProviderSubscriptionStatusRequest{SubscriptionIds: ids})
			if err == nil {
				_, err = stream.Recv()
			}
			requireCode(t, err, codes.InvalidArgument)
		})
	}
}
