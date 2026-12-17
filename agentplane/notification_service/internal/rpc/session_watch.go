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
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const sessionWatchRevalidationInterval = 15 * time.Second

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

// follow subscribes to keys before reading, then sends a snapshot and its deltas. A dropped listener fails the
// stream so a client reconnects and receives a fresh snapshot. A quiet stream revalidates its credential and, when
// set, the caller's authority.
func follow(ctx context.Context, s *Notifications, keys []string, revalidate func(context.Context) error, stream grpc.ServerStreamingServer[pb.WatchSubscriptionsResponse], read func(context.Context) (*pb.SubscriptionSnapshot, time.Time, error)) error {
	if s.wakeups == nil {
		return status.Error(codes.Unavailable, "notification change feed unavailable")
	}
	changes, unsubscribe, err := s.wakeups.SubscribeKey(wakeup.SubscriptionChannel, keys...)
	if err != nil {
		return failure(ctx, err)
	}
	defer unsubscribe()
	if !s.wakeups.Connected() {
		return status.Error(codes.Unavailable, "notification change feed unavailable")
	}
	ticker := time.NewTicker(sessionWatchRevalidationInterval)
	defer ticker.Stop()
	needRead := true
	var due time.Time
	var previous *pb.SubscriptionSnapshot
	for {
		if !s.wakeups.Connected() {
			return status.Error(codes.Unavailable, "notification change feed unavailable")
		}
		if revalidate != nil {
			checkCtx, cancel := context.WithTimeout(ctx, s.timeout)
			err := revalidate(checkCtx)
			cancel()
			if err != nil {
				return failure(ctx, err)
			}
		}
		if needRead {
			readCtx, cancel := context.WithTimeout(ctx, s.timeout)
			snapshot, next, err := read(readCtx)
			cancel()
			if err != nil {
				return failure(ctx, err)
			}
			due = next
			needRead = false
			frame := watchFrame(previous, snapshot)
			previous = snapshot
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
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// watchFrame is the first snapshot, then what changed since previous; nil when nothing did.
func watchFrame(previous, snapshot *pb.SubscriptionSnapshot) *pb.WatchSubscriptionsResponse {
	if previous == nil {
		return &pb.WatchSubscriptionsResponse{Frame: &pb.WatchSubscriptionsResponse_Snapshot{Snapshot: snapshot}}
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
	if len(delta.Upserted) == 0 && len(delta.RemovedIds) == 0 {
		return nil
	}
	return &pb.WatchSubscriptionsResponse{Frame: &pb.WatchSubscriptionsResponse_Delta{Delta: delta}}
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

func (s *Notifications) snapshot(ctx context.Context, session string, caller *subscriptionstore.Owner) (*pb.SubscriptionSnapshot, time.Time, error) {
	snapshot := new(pb.SubscriptionSnapshot)
	if s.reader != nil {
		req := &dispatcherpb.ListSubscriptionsRequest{SessionId: session}
		now := time.Now()
		for {
			page, err := s.reader.ListSubscriptions(ctx, req)
			if err != nil {
				return nil, time.Time{}, err
			}
			for _, sub := range page.GetSubscriptions() {
				req.AfterVersion = sub.Version
				snapshot.Subscriptions = append(snapshot.Subscriptions, &pb.Subscription{Id: sub.SubscriptionId, SessionId: session, Source: sub.Source, Cancelled: sub.Cancelled, ExpiresAt: sub.ExpiresAt, Expired: !sub.ExpiresAt.AsTime().After(now)})
			}
			if len(page.GetSubscriptions()) < 128 {
				break
			}
		}
		// The provider database does not signal Dispatcher state changes.
		return snapshot, now.Add(sessionWatchRevalidationInterval), nil
	}
	current, observed, err := s.store.SessionSubscriptions(ctx, session, caller)
	if err != nil {
		return nil, time.Time{}, err
	}
	for _, sub := range current {
		view, err := subscriptionInfoView(sub, caller != nil)
		if err != nil {
			return nil, time.Time{}, err
		}
		snapshot.Subscriptions = append(snapshot.Subscriptions, view)
	}
	return snapshot, nextSessionChange(current, observed), nil
}

func (s *Notifications) WatchSubscriptions(request *pb.WatchSubscriptionsRequest, stream grpc.ServerStreamingServer[pb.WatchSubscriptionsResponse]) error {
	ctx := stream.Context()
	sessionID := request.GetSessionId()
	caller, err := s.sessionOwner(ctx, sessionID)
	if err != nil {
		return failure(ctx, err)
	}
	var revalidate func(context.Context) error
	if caller != nil {
		revalidate = func(ctx context.Context) error { return s.requireSessionIdentity(ctx, caller.Identity, sessionID) }
	}
	return follow(ctx, s, []string{sessionID}, revalidate, stream, func(ctx context.Context) (*pb.SubscriptionSnapshot, time.Time, error) {
		return s.snapshot(ctx, sessionID, caller)
	})
}
