package rpc

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/notificationprovider"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (s *Notifications) RunProvider(ctx context.Context, client pb.SessionDispatcherClient, provider string) error {
	return (notificationprovider.Client{Dispatcher: client}).Run(ctx, provider, s.timeout, func(ctx context.Context, provider string, watch *pb.ProviderSubscription) (notificationprovider.Follow, error) {
		follow, err := s.prepareWatch(ctx, provider, watch)
		if err != nil || follow != nil || !watch.Accepted {
			return follow, err
		}
		// RefreshFollow just renewed an existing accepted assignment. Diagnostics
		// are independent of delivery and can be retried on the next local refresh.
		id, err := uuid.Parse(watch.SubscriptionId)
		if err != nil {
			return nil, err
		}
		rows, _, err := s.store.ProviderSubscriptions(ctx, []uuid.UUID{id})
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		view, err := providerStatusView(rows[0])
		if err != nil {
			return nil, err
		}
		_, err = client.ReportProviderStatus(ctx, view)
		if status.Code(err) == codes.Unimplemented {
			return nil, nil
		}
		return nil, err
	})
}

func (s *Notifications) prepareWatch(ctx context.Context, provider string, watch *pb.ProviderSubscription) (notificationprovider.Follow, error) {
	id, err := uuid.Parse(watch.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: watch.GetIdentity().GetName(), UID: watch.GetIdentity().GetUid()}}
	expires := watch.GetExpiresAt().AsTime()
	if until := time.Now().Add(2 * time.Minute); expires.After(until) {
		expires = until
	}
	if watch.GetAccepted() {
		ok, err := s.store.RefreshFollow(ctx, id, owner, expires)
		if err != nil || ok {
			return nil, err
		}
	}
	raw := new(notificationspb.Source)
	if err := proto.Unmarshal(watch.SourceSpec, raw); err != nil {
		return nil, err
	}
	if (provider == "github") != (raw.GetGithub() != nil) {
		return nil, errors.New("unexpected watch provider")
	}
	source, err := sourceBody(raw)
	if err != nil {
		return nil, err
	}
	if owner.Identity.Name == "" || owner.Identity.UID == "" {
		return nil, errors.New("missing Session Identity")
	}
	auth, err := s.authorizeWatch(ctx, owner, source)
	if err != nil {
		if !watch.GetAccepted() && status.Code(failure(ctx, err)) == codes.PermissionDenied {
			return nil, notificationprovider.ErrDenied
		}
		return nil, err
	}
	return func(ctx context.Context) error {
		return s.store.Follow(ctx, id, owner, source, auth, expires)
	}, nil
}
