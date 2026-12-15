package rpc

import (
	"context"
	"errors"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
)

// Notifications is the workloads' API: subscriptions that deliver events from a source into a Session's mailbox,
// and the watch of their status.
type Notifications struct {
	notificationspb.UnimplementedNotificationsServer
	reader           dispatcherpb.SessionDispatcherClient
	store            *subscriptionstore.Store
	actions          Actions
	github           GitHub
	sessions         Sessions
	timeout          time.Duration
	wakeups          *wakeups.Hub
	operatorServices map[string]struct{}
	draining         context.Context
	drain            context.CancelFunc
}

func NewNotifications(options Options) *Notifications {
	draining, drain := context.WithCancel(context.Background())
	operatorServices := make(map[string]struct{}, len(options.OperatorReaderServices))
	for _, service := range options.OperatorReaderServices {
		operatorServices[service] = struct{}{}
	}
	return &Notifications{
		store: options.Store, actions: options.Actions, github: options.GitHub, sessions: options.Sessions,
		timeout: options.RequestTimeout, wakeups: options.Wakeups, operatorServices: operatorServices,
		draining: draining, drain: drain,
	}
}

// UseDispatcher switches this endpoint to read-only diagnostics before serving.
func (s *Notifications) UseDispatcher(reader dispatcherpb.SessionDispatcherClient) { s.reader = reader }

// Drain ends ongoing watches before graceful server shutdown.
func (s *Notifications) Drain() { s.drain() }

// identityActor is the authenticated Identity incarnation.
type identityActor struct {
	identity model.Identity
}

// admittedActor is the workload Identity Methods admitted. Its Session authority comes from the Session Dispatcher.
func (s *Notifications) admittedActor(ctx context.Context) (identityActor, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return identityActor{}, admissionRefused{err}
	}
	if identity, ok := admission.(auth.IdentityAdmission); ok {
		return identityActor{identity: model.Identity{Name: identity.Caller.Identity.Name, UID: identity.Caller.Identity.UID}}, nil
	}
	return identityActor{}, admissionRefused{errors.New("workload Identity admission required")}
}

// serve runs handle for the admitted workload under the request timeout.
func serve[Request, Response any](
	ctx context.Context, s *Notifications, request *Request,
	handle func(context.Context, identityActor, *Request) (*Response, error),
) (*Response, error) {
	if s.reader != nil {
		return nil, status.Error(codes.FailedPrecondition, "use the Session Dispatcher subscription API")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	caller, err := s.admittedActor(ctx)
	if err != nil {
		return nil, failure(ctx, err)
	}
	response, err := handle(ctx, caller, request)
	if err != nil {
		return nil, failure(ctx, err)
	}
	return response, nil
}

// serveOwned runs handle under the request timeout for resources owned by the authenticated Identity.
func serveOwned[Request, Response any](
	ctx context.Context, s *Notifications, request *Request,
	handle func(context.Context, subscriptionstore.Owner, *Request) (*Response, error),
) (*Response, error) {
	return serve(ctx, s, request, func(ctx context.Context, caller identityActor, request *Request) (*Response, error) {
		return handle(ctx, subscriptionstore.Owner{Identity: caller.identity}, request)
	})
}

func (s *Notifications) CreateSubscription(ctx context.Context, request *notificationspb.CreateSubscriptionRequest) (*notificationspb.CreateSubscriptionResponse, error) {
	return serve(ctx, s, request, s.createSubscription)
}

func (s *Notifications) createSubscription(ctx context.Context, owner identityActor, request *notificationspb.CreateSubscriptionRequest) (*notificationspb.CreateSubscriptionResponse, error) {
	body, err := subscribeBody(request)
	if err != nil {
		return nil, err
	}
	if err := model.CheckText("session_id", body.SessionID, 1, 200); err != nil {
		return nil, err
	}
	subscription, err := s.subscribe(ctx, owner, body)
	if err != nil {
		return nil, err
	}
	view, err := subscriptionView(subscription)
	return &notificationspb.CreateSubscriptionResponse{Subscription: view}, err
}

func (s *Notifications) ListSubscriptions(ctx context.Context, request *notificationspb.ListSubscriptionsRequest) (*notificationspb.ListSubscriptionsResponse, error) {
	return serveOwned(ctx, s, request, s.listSubscriptions)
}

func (s *Notifications) listSubscriptions(ctx context.Context, owner subscriptionstore.Owner, request *notificationspb.ListSubscriptionsRequest) (*notificationspb.ListSubscriptionsResponse, error) {
	after, err := parseOptionalID("after_id", request.AfterId)
	if err != nil {
		return nil, err
	}
	subscriptions, err := s.store.ListSubscriptions(ctx, owner, after)
	if err != nil {
		return nil, err
	}
	response := &notificationspb.ListSubscriptionsResponse{}
	for _, subscription := range subscriptions {
		view, err := subscriptionView(subscription)
		if err != nil {
			return nil, err
		}
		response.Subscriptions = append(response.Subscriptions, view)
	}
	return response, nil
}

func (s *Notifications) GetSubscription(ctx context.Context, request *notificationspb.GetSubscriptionRequest) (*notificationspb.GetSubscriptionResponse, error) {
	return serveOwned(ctx, s, request, s.getSubscription)
}

func (s *Notifications) getSubscription(ctx context.Context, owner subscriptionstore.Owner, request *notificationspb.GetSubscriptionRequest) (*notificationspb.GetSubscriptionResponse, error) {
	id, err := parseID("subscription_id", request.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	subscription, err := s.store.GetSubscription(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	view, err := subscriptionView(subscription)
	return &notificationspb.GetSubscriptionResponse{Subscription: view}, err
}

func (s *Notifications) RenewSubscription(ctx context.Context, request *notificationspb.RenewSubscriptionRequest) (*notificationspb.RenewSubscriptionResponse, error) {
	return serveOwned(ctx, s, request, s.renewSubscription)
}

func (s *Notifications) renewSubscription(ctx context.Context, owner subscriptionstore.Owner, request *notificationspb.RenewSubscriptionRequest) (*notificationspb.RenewSubscriptionResponse, error) {
	id, err := parseID("subscription_id", request.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	subscription, err := s.store.Renew(ctx, owner, id, request.GetVersion(), lifetimeDays(request.LifetimeDays))
	if err != nil {
		return nil, err
	}
	view, err := subscriptionView(subscription)
	return &notificationspb.RenewSubscriptionResponse{Subscription: view}, err
}

func (s *Notifications) CancelSubscription(ctx context.Context, request *notificationspb.CancelSubscriptionRequest) (*notificationspb.CancelSubscriptionResponse, error) {
	return serveOwned(ctx, s, request, s.cancelSubscription)
}

func (s *Notifications) cancelSubscription(ctx context.Context, owner subscriptionstore.Owner, request *notificationspb.CancelSubscriptionRequest) (*notificationspb.CancelSubscriptionResponse, error) {
	id, err := parseID("subscription_id", request.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	subscription, err := s.store.Cancel(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	view, err := subscriptionView(subscription)
	return &notificationspb.CancelSubscriptionResponse{Subscription: view}, err
}
