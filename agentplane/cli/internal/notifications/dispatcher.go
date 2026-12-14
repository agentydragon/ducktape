package notifications

import (
	"context"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	n "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	d "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// Preserve CLI output during the service cutover. Never retry a failed write
// against another backend: each has its own creation keys and subscriptions.
type subscriptionClient interface {
	CreateSubscription(context.Context, *n.CreateSubscriptionRequest, ...grpc.CallOption) (*n.CreateSubscriptionResponse, error)
	GetSubscription(context.Context, *n.GetSubscriptionRequest, ...grpc.CallOption) (*n.GetSubscriptionResponse, error)
	ListSubscriptions(context.Context, *n.ListSubscriptionsRequest, ...grpc.CallOption) (*n.ListSubscriptionsResponse, error)
	RenewSubscription(context.Context, *n.RenewSubscriptionRequest, ...grpc.CallOption) (*n.RenewSubscriptionResponse, error)
	CancelSubscription(context.Context, *n.CancelSubscriptionRequest, ...grpc.CallOption) (*n.CancelSubscriptionResponse, error)
}
type dispatcherSubscriptions struct {
	client  d.SessionDispatcherClient
	session func() (string, error)
}

func subscriptionView(s *d.MailboxSubscription) *n.Subscription {
	if s == nil {
		return nil
	}
	return &n.Subscription{Id: s.SubscriptionId, SessionId: s.SessionId, Source: s.Source, IdempotencyKey: proto.String(s.IdempotencyKey), Version: proto.Int64(s.Version), Cancelled: s.Cancelled, ExpiresAt: s.ExpiresAt, Expired: !s.ExpiresAt.AsTime().After(time.Now())}
}

func (c dispatcherSubscriptions) CreateSubscription(ctx context.Context, r *n.CreateSubscriptionRequest, opts ...grpc.CallOption) (*n.CreateSubscriptionResponse, error) {
	s, err := c.client.CreateSubscription(ctx, r, opts...)
	return &n.CreateSubscriptionResponse{Subscription: subscriptionView(s)}, err
}

func (c dispatcherSubscriptions) ListSubscriptions(ctx context.Context, r *n.ListSubscriptionsRequest, opts ...grpc.CallOption) (*n.ListSubscriptionsResponse, error) {
	session, err := c.session()
	if err != nil {
		return nil, err
	}
	req := &d.ListSubscriptionsRequest{SessionId: session}
	if r.AfterId != nil {
		req.AfterVersion, err = strconv.ParseInt(r.GetAfterId(), 10, 64)
		if err != nil || req.AfterVersion < 0 {
			return nil, invocation.UsageFailure("--after requires a nonnegative subscription version")
		}
	}
	page, err := c.client.ListSubscriptions(ctx, req, opts...)
	if err != nil {
		return nil, err
	}
	out := new(n.ListSubscriptionsResponse)
	for _, s := range page.GetSubscriptions() {
		out.Subscriptions = append(out.Subscriptions, subscriptionView(s))
	}
	return out, nil
}

func (c dispatcherSubscriptions) GetSubscription(ctx context.Context, r *n.GetSubscriptionRequest, opts ...grpc.CallOption) (*n.GetSubscriptionResponse, error) {
	session, err := c.session()
	if err != nil {
		return nil, err
	}
	ref := &d.SubscriptionRef{SessionId: session, SubscriptionId: r.SubscriptionId}
	s, err := c.client.GetSubscription(ctx, ref, opts...)
	return &n.GetSubscriptionResponse{Subscription: subscriptionView(s)}, err
}

func (c dispatcherSubscriptions) CancelSubscription(ctx context.Context, r *n.CancelSubscriptionRequest, opts ...grpc.CallOption) (*n.CancelSubscriptionResponse, error) {
	session, err := c.session()
	if err != nil {
		return nil, err
	}
	ref := &d.SubscriptionRef{SessionId: session, SubscriptionId: r.SubscriptionId}
	s, err := c.client.CancelSubscription(ctx, ref, opts...)
	return &n.CancelSubscriptionResponse{Subscription: subscriptionView(s)}, err
}

func (c dispatcherSubscriptions) RenewSubscription(ctx context.Context, r *n.RenewSubscriptionRequest, opts ...grpc.CallOption) (*n.RenewSubscriptionResponse, error) {
	session, err := c.session()
	if err != nil {
		return nil, err
	}
	ref := &d.SubscriptionRef{SessionId: session, SubscriptionId: r.SubscriptionId}
	s, err := c.client.RenewSubscription(ctx, &d.RenewSubscriptionRequest{Subscription: ref, Version: r.Version, LifetimeDays: r.LifetimeDays}, opts...)
	return &n.RenewSubscriptionResponse{Subscription: subscriptionView(s)}, err
}
