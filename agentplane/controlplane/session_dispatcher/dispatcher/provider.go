package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ProviderMethods is separate from Methods so it cannot inherit Identity delegation.
func ProviderMethods(providerServices auth.Rule) auth.Methods {
	return auth.Methods{
		dispatcherpb.SessionDispatcherService_ReportProviderStatus_FullMethodName:       providerServices,
		dispatcherpb.SessionDispatcherService_WatchProviderSubscriptions_FullMethodName: providerServices,
		dispatcherpb.SessionDispatcherService_DecideProviderSubscription_FullMethodName: providerServices,
		dispatcherpb.SessionDispatcherService_DeliverProviderObservation_FullMethodName: providerServices,
	}
}

// githubAssignment is the durable mailbox_subscription.provider_spiffe_id
// shared with existing watches. It is not a valid TLS identity.
const githubAssignment = "spiffe://agentplane/notifications"

// providerCaller maps the service admitted by ProviderMethods to its assignment.
func providerCaller(ctx context.Context) (store.ServiceCaller, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return store.ServiceCaller{}, err
	}
	service, ok := admitted.(auth.ServiceAdmission)
	if !ok {
		return store.ServiceCaller{}, status.Error(codes.PermissionDenied, "provider service required")
	}
	switch caller := service.Caller.SPIFFEID; caller {
	case peertls.GitHubObserverURI:
		return store.ServiceCaller{SPIFFEID: githubAssignment}, nil
	case peertls.ActionsURI, peertls.ThreadsURI:
		return store.ServiceCaller{SPIFFEID: caller}, nil
	default:
		return store.ServiceCaller{}, status.Error(codes.PermissionDenied, "provider service required")
	}
}

// Stored assignments fence decisions, discovery and delivery by the exact
// service identity, including when a subscription moves between services.
func authorizeProvider(caller store.ServiceCaller, provider string) error {
	switch provider {
	case "actions":
		if caller.SPIFFEID != peertls.ActionsURI {
			return status.Error(codes.PermissionDenied, "wrong provider service")
		}
		return nil
	case "threads":
		if caller.SPIFFEID != peertls.ThreadsURI {
			return status.Error(codes.PermissionDenied, "wrong provider service")
		}
		return nil
	case "github":
		if caller.SPIFFEID != githubAssignment {
			return status.Error(codes.PermissionDenied, "wrong provider service")
		}
		return nil
	default:
		return status.Error(codes.InvalidArgument, "unknown provider")
	}
}

func providerSubscriptionID(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id.String() != value {
		return uuid.Nil, status.Error(codes.InvalidArgument, "subscription ID must be a canonical UUID")
	}
	return id, nil
}

func (s *Service) DecideProviderSubscription(ctx context.Context, request *dispatcherpb.DecideProviderSubscriptionRequest) (*dispatcherpb.DecideProviderSubscriptionResponse, error) {
	caller, err := providerCaller(ctx)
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
		return nil, apiError(ctx, err)
	}
	var decision store.SubscriptionDecision
	event, ok := entry.Content.(store.MailboxEvent)
	if !ok || json.Unmarshal(event.Payload, &decision) != nil {
		return nil, status.Error(codes.DataLoss, "stored subscription decision is unreadable")
	}
	return &dispatcherpb.DecideProviderSubscriptionResponse{Accepted: decision.Accepted, Detail: decision.Detail, Cursor: entry.Cursor}, nil
}

func (s *Service) DeliverProviderObservation(ctx context.Context, request *dispatcherpb.DeliverProviderObservationRequest) (*dispatcherpb.DeliverProviderObservationResponse, error) {
	caller, err := providerCaller(ctx)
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
	deliveries, err := s.Store.DeliverProviderObservation(ctx, store.MailboxEvent{
		Provider: request.GetProvider(), SourceEventKey: key, Payload: request.GetPayload(), SubscriptionIDs: ids,
		Batchable: request.GetBatchingClass() == dispatcherpb.BatchingClass_BATCHING_CLASS_BATCHABLE,
	}, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.DeliverProviderObservationResponse{Deliveries: deliveries}, nil
}

// WatchProviderSubscriptions subscribes before reading. A coalesced invalidation
// during pagination causes another pass, including UUIDs behind the page cursor.
func (s *Service) WatchProviderSubscriptions(req *dispatcherpb.WatchProviderSubscriptionsRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchProviderSubscriptionsResponse]) error {
	ctx := stream.Context()
	caller, err := providerCaller(ctx)
	if err != nil {
		return err
	}
	if err := authorizeProvider(caller, req.Provider); err != nil {
		return err
	}
	if s.Hub == nil || s.WatchLease <= 0 {
		return status.Error(codes.Unavailable, "provider watch unavailable")
	}
	changed, unsubscribe, err := s.Hub.SubscribeKey(store.ProviderNotifyChannel, req.Provider)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "provider watch unavailable", err)
	}
	defer unsubscribe()
	lease, end := context.WithTimeout(ctx, s.WatchLease)
	defer end()
	if s.ProviderWatchDrain != nil {
		defer context.AfterFunc(s.ProviderWatchDrain, end)()
	}
	// Let an in-flight send finish within the write bound during a planned end.
	// Once it finishes, the handler can send the reconnect frame serially.
	send := func(frame *dispatcherpb.WatchProviderSubscriptionsResponse) error {
		return streaming.SendWithinStatus(ctx, s.watchWriteTimeout(), stream.Send, frame, "provider watch write deadline expired")
	}
	var previous map[string]*dispatcherpb.ProviderSubscription
watch:
	for lease.Err() == nil {
		var expiry <-chan time.Time
		if s.Hub.Connected() {
			current := make(map[string]*dispatcherpb.ProviderSubscription)
			var earliest time.Time
			var after uuid.NullUUID
			for {
				rows, err := s.Store.ListProviderSubscriptions(lease, req.Provider, after, mailboxReadPage, caller)
				if err != nil {
					if lease.Err() != nil && providerWatchReadCanceled(err) {
						break watch
					}
					return apiError(ctx, err)
				}
				for _, row := range rows {
					if lease.Err() != nil {
						break watch
					}
					if row.Identity != nil {
						if row.Identity, err = s.namedIdentity(ctx, row.Identity); err != nil {
							return err
						}
					}
					current[row.SubscriptionId] = row
					if until := row.ExpiresAt.AsTime(); earliest.IsZero() || until.Before(earliest) {
						earliest = until
					}
					if !proto.Equal(previous[row.SubscriptionId], row) {
						if err := send(&dispatcherpb.WatchProviderSubscriptionsResponse{Change: &dispatcherpb.WatchProviderSubscriptionsResponse_Upsert{Upsert: row}}); err != nil {
							return err
						}
					}
				}
				if len(rows) < mailboxReadPage {
					break
				}
				after = uuid.NullUUID{UUID: uuid.MustParse(rows[len(rows)-1].SubscriptionId), Valid: true}
			}
			for id := range previous {
				if lease.Err() != nil {
					break watch
				}
				if current[id] == nil {
					if err := send(&dispatcherpb.WatchProviderSubscriptionsResponse{Change: &dispatcherpb.WatchProviderSubscriptionsResponse_RemovedId{RemovedId: id}}); err != nil {
						return err
					}
				}
			}
			if lease.Err() != nil {
				break watch
			}
			if previous == nil {
				if err := send(&dispatcherpb.WatchProviderSubscriptionsResponse{Change: &dispatcherpb.WatchProviderSubscriptionsResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}); err != nil {
					return err
				}
			}
			previous = current
			if !earliest.IsZero() {
				expiry = time.After(time.Until(earliest))
			}
		}
		select {
		case <-lease.Done():
			break watch
		case <-changed:
		case <-expiry:
		}
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	// A write that timed out or was interrupted can still be in flight. Those paths
	// already returned, so this send cannot overlap an earlier write.
	return send(&dispatcherpb.WatchProviderSubscriptionsResponse{
		Change: &dispatcherpb.WatchProviderSubscriptionsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
	})
}

func providerWatchReadCanceled(err error) bool {
	var sqlErr interface{ SQLState() string }
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &sqlErr) && sqlErr.SQLState() == "57014")
}
