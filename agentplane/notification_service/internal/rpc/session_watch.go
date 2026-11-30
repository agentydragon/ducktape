package rpc

import (
	"context"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	pb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

const sessionWatchHeartbeat = 15 * time.Second

// sessionOwner admits the configured app reader to the namespace, returned as a nil owner, and other
// callers only when the Session authority recorded their exact Identity for that Session.
func (s *Notifications) sessionOwner(ctx context.Context, sessionID string) (*subscriptionstore.Owner, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if sessionID == "" || len([]rune(sessionID)) > 200 {
		return nil, invalidRequest("session_id must contain between 1 and 200 characters")
	}
	operator, err := s.operator(ctx)
	if err != nil || operator {
		return nil, err
	}
	caller, err := s.admittedActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireSessionIdentity(ctx, caller.identity, sessionID); err != nil {
		return nil, err
	}
	return &subscriptionstore.Owner{Identity: caller.identity}, nil
}

// nextSessionChange is when a subscription's expiry or GitHub access validity next changes what a watch shows.
func nextSessionChange(subscriptions []subscriptionstore.Subscription, observed time.Time) time.Time {
	var next time.Time
	consider := func(value time.Time) {
		if value.After(observed) && (next.IsZero() || value.Before(next)) {
			next = value
		}
	}
	for _, sub := range subscriptions {
		consider(sub.ExpiresAt)
		if github, ok := sub.SourceStatus.(sourceadapter.GitHubStatus); ok {
			for _, access := range github.Status.Access {
				if access.CurrentlyValid && access.ValidUntil != nil {
					consider(*access.ValidUntil)
				}
			}
		}
	}
	return next
}

// followSession subscribes before reading. A dropped listener fails the stream so a client reconnects
// and receives a fresh snapshot. A quiet stream revalidates its credential and sends bounded heartbeats.
func followSession[T any](ctx context.Context, s *Notifications, sessionID string, caller *subscriptionstore.Owner, stream grpc.ServerStreamingServer[T], read func(context.Context) (*T, time.Time, error), heartbeat *T) error {
	if s.wakeups == nil {
		return status.Error(codes.Unavailable, "notification change feed unavailable")
	}
	changes, unsubscribe, err := s.wakeups.SubscribeKey(wakeup.SubscriptionChannel, sessionID)
	if err != nil {
		return failure(ctx, err)
	}
	defer unsubscribe()
	if !s.wakeups.Connected() {
		return status.Error(codes.Unavailable, "notification change feed unavailable")
	}
	ticker := time.NewTicker(sessionWatchHeartbeat)
	defer ticker.Stop()
	needRead := true
	var due time.Time
	for {
		if !s.wakeups.Connected() {
			return status.Error(codes.Unavailable, "notification change feed unavailable")
		}
		if caller != nil {
			checkCtx, cancel := context.WithTimeout(ctx, s.timeout)
			err := s.requireSessionIdentity(checkCtx, caller.Identity, sessionID)
			cancel()
			if err != nil {
				return failure(ctx, err)
			}
		}
		if needRead {
			readCtx, cancel := context.WithTimeout(ctx, s.timeout)
			frame, next, err := read(readCtx)
			cancel()
			if err != nil {
				return failure(ctx, err)
			}
			due = next
			needRead = false
			if frame != nil {
				if err := auth.RevalidateStream(ctx); err != nil {
					return err
				}
				if err := sendWithin(ctx, stream, s.timeout, frame); err != nil {
					return err
				}
			}
		}
		var timer *time.Timer
		var dueChan <-chan time.Time
		if !due.IsZero() {
			timer = time.NewTimer(time.Until(due))
			dueChan = timer.C
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return status.FromContextError(ctx.Err()).Err()
		case <-s.draining.Done():
			if timer != nil {
				timer.Stop()
			}
			return nil
		case <-changes:
			needRead = true
		case <-dueChan:
			needRead = true
		case <-ticker.C:
			if err := auth.RevalidateStream(ctx); err != nil {
				if timer != nil {
					timer.Stop()
				}
				return err
			}
			if err := sendWithin(ctx, stream, s.timeout, heartbeat); err != nil {
				if timer != nil {
					timer.Stop()
				}
				return err
			}
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func subscriptionInfoView(sub subscriptionstore.Subscription, owner bool) (*pb.Subscription, error) {
	view, err := subscriptionView(sub)
	if err != nil {
		return nil, err
	}
	if !owner {
		view.IdempotencyKey = nil
		view.Version = nil
	}
	return view, nil
}

func (s *Notifications) WatchSubscriptions(request *pb.WatchSubscriptionsRequest, stream grpc.ServerStreamingServer[pb.WatchSubscriptionsResponse]) error {
	ctx := stream.Context()
	caller, err := s.sessionOwner(ctx, request.GetSessionId())
	if err != nil {
		return failure(ctx, err)
	}
	var previous *pb.SubscriptionSnapshot
	read := func(ctx context.Context) (*pb.WatchSubscriptionsResponse, time.Time, error) {
		current, observed, err := s.store.SessionSubscriptions(ctx, request.GetSessionId(), caller)
		if err != nil {
			return nil, time.Time{}, err
		}
		snapshot := &pb.SubscriptionSnapshot{}
		for _, sub := range current {
			view, err := subscriptionInfoView(sub, caller != nil)
			if err != nil {
				return nil, time.Time{}, err
			}
			snapshot.Subscriptions = append(snapshot.Subscriptions, view)
		}
		if previous == nil {
			previous = snapshot
			return &pb.WatchSubscriptionsResponse{Frame: &pb.WatchSubscriptionsResponse_Snapshot{Snapshot: snapshot}}, nextSessionChange(current, observed), nil
		}
		delta := &pb.SubscriptionDelta{}
		old := make(map[string]*pb.Subscription, len(previous.Subscriptions))
		for _, sub := range previous.Subscriptions {
			old[sub.Id] = sub
		}
		for _, sub := range snapshot.Subscriptions {
			if !proto.Equal(old[sub.Id], sub) {
				delta.Upserted = append(delta.Upserted, sub)
			}
			delete(old, sub.Id)
		}
		for id := range old {
			delta.RemovedIds = append(delta.RemovedIds, id)
		}
		slices.Sort(delta.RemovedIds)
		previous = snapshot
		if len(delta.Upserted) == 0 && len(delta.RemovedIds) == 0 {
			return nil, nextSessionChange(current, observed), nil
		}
		return &pb.WatchSubscriptionsResponse{Frame: &pb.WatchSubscriptionsResponse_Delta{Delta: delta}}, nextSessionChange(current, observed), nil
	}
	return followSession(ctx, s, request.GetSessionId(), caller, stream, read, &pb.WatchSubscriptionsResponse{Frame: &pb.WatchSubscriptionsResponse_Heartbeat{Heartbeat: &emptypb.Empty{}}})
}
