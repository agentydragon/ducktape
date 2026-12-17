package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ProviderMethods is separate from Methods so it cannot inherit Identity delegation.
func ProviderMethods(providerServices auth.Rule) auth.Methods {
	return auth.Methods{
		dispatcherpb.SessionDispatcher_ListProviderSubscriptions_FullMethodName:  providerServices,
		dispatcherpb.SessionDispatcher_DecideProviderSubscription_FullMethodName: providerServices,
		dispatcherpb.SessionDispatcher_DeliverProviderObservation_FullMethodName: providerServices,
	}
}

func (s *Service) providerCaller(ctx context.Context) (store.ServiceCaller, error) {
	caller, err := s.caller(ctx)
	if err != nil {
		return store.ServiceCaller{}, err
	}
	service, ok := caller.(store.ServiceCaller)
	if !ok || (service.SPIFFEID != peertls.NotificationsURI && service.SPIFFEID != peertls.ActionsURI) {
		return store.ServiceCaller{}, status.Error(codes.PermissionDenied, "provider service required")
	}
	return service, nil
}

// Stored assignments fence decisions, discovery and delivery by the exact
// service identity, including when a subscription moves between services.
func authorizeProvider(caller store.ServiceCaller, provider string) error {
	switch provider {
	case "actions":
		// Notifications may still serve watches assigned to it before handoff.
		return nil
	case "github":
		if caller.SPIFFEID != peertls.NotificationsURI {
			return status.Error(codes.PermissionDenied, "wrong provider service")
		}
		return nil
	default:
		return status.Error(codes.InvalidArgument, "provider must be github or actions")
	}
}

func providerSubscriptionID(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id.String() != value {
		return uuid.Nil, status.Error(codes.InvalidArgument, "subscription ID must be a canonical UUID")
	}
	return id, nil
}

func (s *Service) ListProviderSubscriptions(ctx context.Context, request *dispatcherpb.ListProviderSubscriptionsRequest) (*dispatcherpb.ListProviderSubscriptionsResponse, error) {
	caller, err := s.providerCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := authorizeProvider(caller, request.GetProvider()); err != nil {
		return nil, err
	}
	var after uuid.NullUUID
	if request.GetAfterId() != "" {
		after.UUID, err = providerSubscriptionID(request.GetAfterId())
		if err != nil {
			return nil, err
		}
		after.Valid = true
	}
	limit := int(request.GetLimit())
	if limit == 0 {
		limit = mailboxReadPage
	}
	if limit > mailboxReadPage {
		return nil, status.Error(codes.InvalidArgument, "limit exceeds 100")
	}
	subs, err := s.Store.ListProviderSubscriptions(ctx, request.GetProvider(), after, limit+1, caller)
	if err != nil {
		return nil, apiError(err)
	}
	response := &dispatcherpb.ListProviderSubscriptionsResponse{Subscriptions: subs}
	if len(subs) > limit {
		response.Subscriptions = subs[:limit]
		response.NextAfterId = subs[limit-1].GetSubscriptionId()
	}
	return response, nil
}

func (s *Service) DecideProviderSubscription(ctx context.Context, request *dispatcherpb.DecideProviderSubscriptionRequest) (*dispatcherpb.DecideProviderSubscriptionResponse, error) {
	caller, err := s.providerCaller(ctx)
	if err != nil {
		return nil, err
	}
	id, err := providerSubscriptionID(request.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	if request.Accepted == nil || (!request.GetAccepted() && strings.TrimSpace(request.GetDetail()) == "") {
		return nil, status.Error(codes.InvalidArgument, "decision required with an explanation on rejection")
	}
	entry, err := s.Store.DecideSubscription(ctx, id, store.SubscriptionDecision{Accepted: request.GetAccepted(), Detail: request.GetDetail()}, caller)
	if errors.Is(err, store.ErrSubscriptionInactive) {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "subscription not found")
	}
	if err != nil {
		return nil, apiError(err)
	}
	var decision store.SubscriptionDecision
	event, ok := entry.Content.(store.MailboxEvent)
	if !ok || json.Unmarshal(event.Payload, &decision) != nil {
		return nil, status.Error(codes.DataLoss, "stored subscription decision is unreadable")
	}
	return &dispatcherpb.DecideProviderSubscriptionResponse{Accepted: decision.Accepted, Detail: decision.Detail, Cursor: entry.Cursor}, nil
}

func (s *Service) DeliverProviderObservation(ctx context.Context, request *dispatcherpb.DeliverProviderObservationRequest) (*dispatcherpb.DeliverProviderObservationResponse, error) {
	caller, err := s.providerCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := authorizeProvider(caller, request.GetProvider()); err != nil {
		return nil, err
	}
	key := request.GetSourceEventKey()
	if key == "" || strings.ContainsRune(key, 0) || strings.HasPrefix(key, "subscription-decision:") {
		return nil, status.Error(codes.InvalidArgument, "empty, invalid or reserved source event key")
	}
	ids := request.GetSubscriptionIds()
	if len(ids) == 0 || len(ids) > 100 {
		return nil, status.Error(codes.InvalidArgument, "supply 1-100 subscription IDs")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if _, err := providerSubscriptionID(id); err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, status.Error(codes.InvalidArgument, "duplicate subscription ID")
		}
		seen[id] = true
	}
	deliveries, err := s.Store.DeliverProviderObservation(ctx, store.MailboxEvent{Provider: request.GetProvider(), SourceEventKey: key, Payload: request.GetPayload(), SubscriptionIDs: ids}, caller)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.DeliverProviderObservationResponse{Deliveries: deliveries}, nil
}
