package rpc

import (
	"context"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxProviderWatchIDs matches the Dispatcher's active subscriptions per Session.
const maxProviderWatchIDs = 64

func providerWatchIDs(values []string) ([]uuid.UUID, error) {
	if len(values) == 0 || len(values) > maxProviderWatchIDs {
		return nil, invalidRequest("subscription_ids must name between 1 and %d subscriptions", maxProviderWatchIDs)
	}
	ids := make([]uuid.UUID, 0, len(values))
	seen := make(map[uuid.UUID]struct{}, len(values))
	for _, value := range values {
		id, err := parseID("subscription_ids", value)
		if err != nil {
			return nil, err
		}
		if _, repeated := seen[id]; repeated {
			return nil, invalidRequest("subscription_ids repeats %s", id)
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

// providerStatusView hides what a provider row holds only for scheduling: its local key, creation key,
// version and lease expiry.
func providerStatusView(sub subscriptionstore.Subscription) (*pb.Subscription, error) {
	view, err := subscriptionView(sub)
	if err != nil {
		return nil, err
	}
	view.SessionId, view.IdempotencyKey, view.Version, view.ExpiresAt = "", nil, nil, nil
	return view, nil
}

func (s *Notifications) WatchProviderSubscriptionStatus(request *pb.WatchProviderSubscriptionStatusRequest, stream grpc.ServerStreamingServer[pb.WatchSubscriptionsResponse]) error {
	ctx := stream.Context()
	ids, err := providerWatchIDs(request.GetSubscriptionIds())
	if err != nil {
		return failure(ctx, err)
	}
	operator, err := s.operator(ctx)
	if err != nil {
		return failure(ctx, err)
	}
	if !operator {
		return status.Error(codes.PermissionDenied, "operator reader service required")
	}
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		keys = append(keys, subscriptionstore.ProviderKey(id))
	}
	return follow(ctx, s, keys, nil, stream, func(ctx context.Context) (*pb.SubscriptionSnapshot, time.Time, error) {
		current, observed, err := s.store.ProviderSubscriptions(ctx, ids)
		if err != nil {
			return nil, time.Time{}, err
		}
		snapshot := new(pb.SubscriptionSnapshot)
		for _, sub := range current {
			view, err := providerStatusView(sub)
			if err != nil {
				return nil, time.Time{}, err
			}
			snapshot.Subscriptions = append(snapshot.Subscriptions, view)
		}
		return snapshot, nextSessionChange(current, observed), nil
	})
}
