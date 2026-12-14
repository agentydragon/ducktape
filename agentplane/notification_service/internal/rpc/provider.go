package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// RunProvider rediscovers pending and accepted subscriptions. IDs sort randomly:
// each pass starts over, including after a failed page or a lost decision receipt.
func (s *Notifications) RunProvider(ctx context.Context, client pb.SessionDispatcherClient, provider string) error {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.scanProvider(ctx, client, provider); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "provider scan failed", "provider", provider, "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Notifications) scanProvider(ctx context.Context, client pb.SessionDispatcherClient, provider string) error {
	req := &pb.ListProviderSubscriptionsRequest{Provider: provider}
	for {
		call, cancel := context.WithTimeout(ctx, s.timeout)
		page, err := client.ListProviderSubscriptions(call, req)
		cancel()
		if err != nil {
			return err
		}
		for _, watch := range page.GetSubscriptions() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			call, cancel := context.WithTimeout(ctx, s.timeout)
			err := s.followWatch(call, client, provider, watch)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "provider watch deferred", "provider", provider, "subscription", watch.GetSubscriptionId(), "error_type", fmt.Sprintf("%T", err))
			}
		}
		if page.GetNextAfterId() == "" {
			return nil
		}
		req.AfterId = page.NextAfterId
	}
}

func (s *Notifications) followWatch(ctx context.Context, client pb.SessionDispatcherClient, provider string, watch *pb.ProviderSubscription) error {
	id, err := uuid.Parse(watch.GetSubscriptionId())
	if err != nil {
		return err
	}
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: watch.GetIdentity().GetName(), UID: watch.GetIdentity().GetUid()}}
	expires := watch.GetExpiresAt().AsTime()
	if until := time.Now().Add(2 * time.Minute); expires.After(until) {
		expires = until
	}
	if watch.GetAccepted() {
		ok, err := s.store.RefreshFollow(ctx, id, owner, expires)
		if err != nil || ok {
			return err
		}
	}
	raw := new(notificationspb.Source)
	if err := proto.Unmarshal(watch.SourceSpec, raw); err != nil {
		return err
	}
	if (provider == "github") != (raw.GetGithub() != nil) {
		return errors.New("unexpected watch provider")
	}
	source, err := sourceBody(raw)
	if err != nil {
		return err
	}
	if owner.Identity.Name == "" || owner.Identity.UID == "" {
		return errors.New("missing Session Identity")
	}
	auth, err := s.authorizeWatch(ctx, owner, source)
	if err != nil {
		if watch.GetAccepted() || status.Code(failure(ctx, err)) != codes.PermissionDenied {
			return err
		}
		_, err = client.DecideProviderSubscription(ctx, &pb.DecideProviderSubscriptionRequest{
			SubscriptionId: id.String(), Accepted: proto.Bool(false), Detail: fmt.Sprintf("%s source unavailable or unauthorized", provider),
		})
		return err
	}
	if !watch.GetAccepted() {
		receipt, err := client.DecideProviderSubscription(ctx, &pb.DecideProviderSubscriptionRequest{SubscriptionId: id.String(), Accepted: proto.Bool(true)})
		if err != nil || !receipt.GetAccepted() {
			return err
		}
	}
	return s.store.Follow(ctx, id, owner, source, auth, expires)
}
