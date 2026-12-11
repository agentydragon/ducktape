package rpc

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	pb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"google.golang.org/grpc/codes"
)

func TestSubscriptionWatchUpdatesWhenExpiryFallsDue(t *testing.T) {
	s := newServer(t)
	sub := s.subscribe(t, "expires")
	postgres.Exec(t, s.db, `UPDATE subscription SET expires_at = $2 WHERE id = $1`, sub.GetId(), time.Now().Add(2*time.Second))
	stream, err := s.client.WatchSubscriptions(bearing(t, operatorCaller), &pb.WatchSubscriptionsRequest{SessionId: testSession})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || len(first.GetSnapshot().GetSubscriptions()) != 1 || first.GetSnapshot().GetSubscriptions()[0].GetExpired() {
		t.Fatalf("initial = %v, %v", first, err)
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if delta := frame.GetDelta(); delta != nil && len(delta.GetUpserted()) == 1 && delta.GetUpserted()[0].GetExpired() {
			break
		}
	}
}

func TestDrainingEndsOpenWatches(t *testing.T) {
	s := newServer(t)
	stream, err := s.client.WatchSubscriptions(bearing(t, operatorCaller), &pb.WatchSubscriptionsRequest{SessionId: testSession})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	s.notifications.Drain()
	if _, err := stream.Recv(); err != io.EOF {
		t.Fatalf("drain end = %v", err)
	}
}

func TestSessionWatchContinuesWhenItsSessionHasNoPlacement(t *testing.T) {
	s := newServer(t)
	s.subscribe(t, "watch-fence")
	stream, err := s.client.WatchSubscriptions(bearing(t, identityCaller), &pb.WatchSubscriptionsRequest{SessionId: testSession})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := stream.Recv(); err != nil || first.GetSnapshot() == nil {
		t.Fatalf("initial = %v, %v", first, err)
	}
	s.openings.sessions[testSession].Placement = nil
	added := s.subscribe(t, "after-placement-removal")
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatalf("watch ended before showing the new subscription: %v", err)
		}
		for _, upserted := range frame.GetDelta().GetUpserted() {
			if upserted.GetId() == added.GetId() {
				return
			}
		}
	}
}

func TestWorkloadWatchBoundsDispatcherIdentityLookups(t *testing.T) {
	for _, test := range []struct {
		name              string
		hangAfterSnapshot bool
	}{
		{name: "initial Session lookup"},
		{name: "watch revalidation", hangAfterSnapshot: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t, func(c *serverConfig) { c.requestTimeout = 100 * time.Millisecond })
			sub := s.subscribe(t, "lookup-timeout")
			if !test.hangAfterSnapshot {
				s.openings.hangs = true
			}
			// The client deadline bounds a broken service; a backend timeout must end the watch first.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			stream, err := s.client.WatchSubscriptions(context.WithValue(ctx, callerContextKey{}, identityCaller), &pb.WatchSubscriptionsRequest{SessionId: testSession})
			if err != nil {
				t.Fatal(err)
			}
			if test.hangAfterSnapshot {
				if first, err := stream.Recv(); err != nil || first.GetSnapshot() == nil {
					t.Fatalf("initial = %v, %v", first, err)
				}
				s.openings.hangs = true
				s.record(t, sub, 1)
			}
			_, err = stream.Recv()
			if ctx.Err() != nil {
				t.Fatal("Dispatcher Identity lookup outlived the backend timeout and reached the client deadline")
			}
			requireCode(t, err, codes.Unavailable)
		})
	}
}

// The Session lookup after a quiet revalidation tick is the boundary after which an old server
// would already have sent a heartbeat. The next frame must be the actual subscription change.
func TestQuietSubscriptionWatchRevalidatesWithoutSendingAFrame(t *testing.T) {
	s := newServer(t)
	sub := s.subscribe(t, "quiet-watch")
	s.openings.observed = make(chan struct{}, 10)
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()
	stream, err := s.client.WatchSubscriptions(context.WithValue(ctx, callerContextKey{}, identityCaller), &pb.WatchSubscriptionsRequest{SessionId: testSession})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := stream.Recv(); err != nil || first.GetSnapshot() == nil {
		t.Fatalf("initial = %v, %v", first, err)
	}
	// Consume the admission and initial-read lookups before awaiting the quiet tick.
	for len(s.openings.observed) > 0 {
		<-s.openings.observed
	}
	select {
	case <-s.openings.observed:
	case <-ctx.Done():
		t.Fatal("quiet watch did not revalidate Session ownership")
	}
	postgres.Exec(t, s.db, `UPDATE subscription SET cancelled = true WHERE id = $1`, sub.GetId())
	frame, err := stream.Recv()
	if err != nil || len(frame.GetDelta().GetUpserted()) != 1 || !frame.GetDelta().GetUpserted()[0].GetCancelled() {
		t.Fatalf("next frame = %v, %v; want cancelled subscription delta", frame, err)
	}
}
