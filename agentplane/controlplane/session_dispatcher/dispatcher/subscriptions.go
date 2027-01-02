package dispatcher

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/sourcecodec"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// subscriptionReader admits the Session's mailbox readers: its owning Identity,
// scoped by the store, or any Dispatcher service.
func (s *Service) subscriptionReader(ctx context.Context, session string) (store.Caller, error) {
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	if s.SubscriptionLimits == nil {
		return nil, status.Error(codes.Unavailable, "Dispatcher subscription management is disabled")
	}
	if session == "" || strings.ContainsRune(session, 0) || utf8.RuneCountInString(session) > 200 {
		return nil, status.Error(codes.InvalidArgument, "session_id must have 1 to 200 characters")
	}
	return caller, nil
}

func (s *Service) subscriptionOwner(ctx context.Context, session string) (store.IdentityCaller, error) {
	caller, err := s.subscriptionReader(ctx, session)
	if err != nil {
		return store.IdentityCaller{}, err
	}
	identity, ok := caller.(store.IdentityCaller)
	if !ok {
		return store.IdentityCaller{}, status.Error(codes.PermissionDenied, "subscription management requires a Session owner Identity")
	}
	return identity, nil
}

func subscriptionResult(ctx context.Context, sub *store.Subscription, err error) (*dispatcherpb.MailboxSubscription, error) {
	switch {
	case errors.Is(err, store.ErrSubscriptionConflict):
		return nil, status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, store.ErrSubscriptionQuota):
		return nil, status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, store.ErrSubscriptionVersion), errors.Is(err, store.ErrSubscriptionInactive):
		return nil, status.Error(codes.Aborted, "subscription changed or cannot be renewed")
	case errors.Is(err, store.ErrNotFound):
		return nil, status.Error(codes.NotFound, "Session or subscription not found")
	case err != nil:
		return nil, apiError(ctx, err)
	}
	source := new(notificationspb.Source)
	if err := proto.Unmarshal(sub.Source, source); err != nil {
		return nil, status.Errorf(codes.Internal, "invalid stored subscription source: %v", err)
	}
	return &dispatcherpb.MailboxSubscription{
		SessionId: sub.SessionID, SubscriptionId: sub.ID.String(), Source: source,
		IdempotencyKey: sub.Key, Version: sub.Version, ExpiresAt: timestamppb.New(sub.ExpiresAt),
		Cancelled: sub.Cancelled, Accepted: sub.Accepted, DecisionCursor: sub.DecisionCursor,
	}, nil
}

func subscriptionDays(days *int32) (int32, error) {
	if days == nil {
		return 7, nil
	}
	if *days < 1 || *days > 30 {
		return 0, status.Error(codes.InvalidArgument, "lifetime_days must be 1 to 30")
	}
	return *days, nil
}

func (s *Service) CreateSubscription(ctx context.Context, r *notificationspb.CreateSubscriptionRequest) (*dispatcherpb.CreateSubscriptionResponse, error) {
	owner, err := s.subscriptionOwner(ctx, r.GetSessionId())
	if err != nil {
		return nil, err
	}
	sub, err := s.createSubscription(ctx, r, owner)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.CreateSubscriptionResponse{Subscription: sub}, nil
}

// SetupThreadSubscription only provisions the initial watch. The provider
// independently authorizes the Session's recorded Identity before delivery.
// TODO: revisit creation and renewal after the authored Thread trial.
func (s *Service) SetupThreadSubscription(ctx context.Context, r *dispatcherpb.SetupThreadSubscriptionRequest) (*dispatcherpb.SetupThreadSubscriptionResponse, error) {
	caller, err := s.subscriptionReader(ctx, r.GetSessionId())
	if err != nil {
		return nil, err
	}
	if caller != (store.ServiceCaller{SPIFFEID: peertls.AppURI}) {
		return nil, status.Error(codes.PermissionDenied, "operator required")
	}
	id, err := uuid.Parse(r.GetThreadId())
	if err != nil || id == uuid.Nil || id.String() != r.GetThreadId() {
		return nil, status.Error(codes.InvalidArgument, "canonical Thread UUID required")
	}
	row, err := s.Store.GetSession(ctx, r.SessionId)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	if r.ExpectedIdentityUid == "" || row.ExecutionIdentity.GetUid() != r.ExpectedIdentityUid {
		return nil, status.Error(codes.FailedPrecondition, "Session Identity changed")
	}
	sub, err := s.createSubscription(ctx, &notificationspb.CreateSubscriptionRequest{
		SessionId: r.SessionId, IdempotencyKey: "thread-setup:" + id.String(), LifetimeDays: proto.Int32(30),
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Threads{Threads: &notificationspb.ThreadSource{ThreadId: id.String()}}},
	}, caller)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.SetupThreadSubscriptionResponse{Subscription: sub}, nil
}

func (s *Service) createSubscription(ctx context.Context, r *notificationspb.CreateSubscriptionRequest, owner store.Caller) (*dispatcherpb.MailboxSubscription, error) {
	if r.GetIdempotencyKey() == "" || strings.ContainsRune(r.GetIdempotencyKey(), 0) || utf8.RuneCountInString(r.GetIdempotencyKey()) > 200 {
		return nil, status.Error(codes.InvalidArgument, "idempotency_key must have 1 to 200 characters")
	}
	days, err := subscriptionDays(r.LifetimeDays)
	if err != nil {
		return nil, err
	}
	provider, data, err := sourcecodec.Canonical(r.GetSource())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	principal := githubAssignment
	watched := r.Source.GetSession().GetSessionId()
	switch provider {
	case "actions":
		principal = peertls.ActionsURI
	case "sessions":
		if len(r.GetSource().GetSession().GetEvents()) == 0 {
			return nil, status.Error(codes.InvalidArgument, "Session subscriptions require at least one event")
		}
		principal = peertls.SessionsURI
		identity, ok := owner.(store.IdentityCaller)
		if !ok {
			return nil, status.Error(codes.PermissionDenied, "Session watches require the inbox owner")
		}
		if err := s.authorizeSessionWatch(ctx, identity, r.SessionId, watched); err != nil {
			return nil, err
		}
	case "threads":
		principal = peertls.ThreadsURI
	}
	spec := store.SubscriptionSpec{
		Key: r.IdempotencyKey, Days: days, Provider: provider,
		ProviderSPIFFEID: principal, Source: data, WatchedSessionID: watched,
	}
	created, err := s.Store.CreateSubscription(ctx, r.SessionId, spec, s.SubscriptionLimits, owner)
	return subscriptionResult(ctx, created, err)
}

func (s *Service) subscriptionTarget(ctx context.Context, sessionID, subscriptionID string) (store.IdentityCaller, uuid.UUID, error) {
	owner, err := s.subscriptionOwner(ctx, sessionID)
	if err != nil {
		return owner, uuid.Nil, err
	}
	id, err := uuid.Parse(subscriptionID)
	if err != nil {
		return owner, uuid.Nil, status.Error(codes.InvalidArgument, "subscription_id must be a UUID")
	}
	return owner, id, nil
}

func (s *Service) GetSubscription(ctx context.Context, r *dispatcherpb.GetSubscriptionRequest) (*dispatcherpb.GetSubscriptionResponse, error) {
	caller, err := s.subscriptionReader(ctx, r.GetSessionId())
	if err != nil {
		return nil, err
	}
	// List and watch redact creation keys for services. Detail reads require an
	// Identity, which may have been granted admin scope for this Action.
	if _, bareService := caller.(store.ServiceCaller); bareService {
		return nil, status.Error(codes.PermissionDenied, "subscription details require an Identity")
	}
	id, err := uuid.Parse(r.GetSubscriptionId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "subscription_id must be a UUID")
	}
	row, err := s.Store.GetSubscription(ctx, r.SessionId, id, caller)
	sub, err := subscriptionResult(ctx, row, err)
	if err != nil {
		return nil, err
	}
	response := &dispatcherpb.GetSubscriptionResponse{Subscription: sub}
	if row.Diagnostics != nil {
		response.ProviderStatus = new(notificationspb.Subscription)
		if err := proto.Unmarshal(row.Diagnostics, response.ProviderStatus); err != nil {
			return nil, rpcerror.Fail(ctx, codes.DataLoss, "invalid provider status", err)
		}
	}
	return response, nil
}

func (s *Service) CancelSubscription(ctx context.Context, r *dispatcherpb.CancelSubscriptionRequest) (*dispatcherpb.CancelSubscriptionResponse, error) {
	owner, id, err := s.subscriptionTarget(ctx, r.GetSessionId(), r.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	cancelled, err := s.Store.UpdateSubscription(ctx, r.SessionId, id, nil, owner)
	sub, err := subscriptionResult(ctx, cancelled, err)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.CancelSubscriptionResponse{Subscription: sub}, nil
}

func (s *Service) RenewSubscription(ctx context.Context, r *dispatcherpb.RenewSubscriptionRequest) (*dispatcherpb.RenewSubscriptionResponse, error) {
	owner, id, err := s.subscriptionTarget(ctx, r.GetSubscription().GetSessionId(), r.GetSubscription().GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	days, err := subscriptionDays(r.LifetimeDays)
	if err != nil {
		return nil, err
	}
	if r.Version <= 0 {
		return nil, status.Error(codes.InvalidArgument, "version must be positive")
	}
	current, err := s.Store.GetSubscription(ctx, r.Subscription.SessionId, id, owner)
	sub, err := subscriptionResult(ctx, current, err)
	if err != nil {
		return nil, err
	}
	if target := sub.Source.GetSession(); target != nil {
		if err := s.authorizeSessionWatch(ctx, owner, r.Subscription.SessionId, target.SessionId); err != nil {
			return nil, err
		}
	}
	updated, err := s.Store.UpdateSubscription(ctx, r.Subscription.SessionId, id, &store.Renewal{Days: days, Version: r.Version, Limits: s.SubscriptionLimits}, owner)
	renewed, err := subscriptionResult(ctx, updated, err)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.RenewSubscriptionResponse{Subscription: renewed}, nil
}

func (s *Service) ListSubscriptions(ctx context.Context, r *dispatcherpb.ListSubscriptionsRequest) (*dispatcherpb.ListSubscriptionsResponse, error) {
	// Services (the app, Notifications diagnostics) read for an authorized
	// operator. Never forward them creation keys.
	caller, err := s.subscriptionReader(ctx, r.GetSessionId())
	if err != nil {
		return nil, err
	}
	internal := store.Privileged(caller)
	if r.AfterVersion < 0 {
		return nil, status.Error(codes.InvalidArgument, "after_version must be nonnegative")
	}
	rows, err := s.Store.ListSubscriptions(ctx, r.SessionId, r.AfterVersion, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	page := new(dispatcherpb.ListSubscriptionsResponse)
	for _, row := range rows {
		sub, err := subscriptionResult(ctx, row, nil)
		if err != nil {
			return nil, err
		}
		if internal {
			sub.IdempotencyKey = ""
		}
		page.Subscriptions = append(page.Subscriptions, sub)
	}
	return page, nil
}

func (s *Service) WatchSubscriptions(r *dispatcherpb.WatchSubscriptionsRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchSubscriptionsResponse]) error {
	ctx := stream.Context()
	reader, err := s.subscriptionReader(ctx, r.GetSessionId())
	if err != nil {
		return err
	}
	if r.AfterVersion < 0 {
		return status.Error(codes.InvalidArgument, "after_version must be nonnegative")
	}
	if s.Hub == nil || s.WatchLease <= 0 {
		return status.Error(codes.Unavailable, "subscription watch unavailable")
	}
	changed, unsubscribe, err := s.Hub.SubscribeKey(store.MailboxNotifyChannel, r.SessionId)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "subscription watch unavailable", err)
	}
	defer unsubscribe()
	lease, end := context.WithTimeout(ctx, s.WatchLease)
	defer end()
	send := func(frame *dispatcherpb.WatchSubscriptionsResponse) error {
		err := streaming.SendWithin(lease, s.watchWriteTimeout(), stream.Send, frame)
		if errors.Is(err, streaming.ErrSendTimeout) {
			return status.Error(codes.DeadlineExceeded, "subscription watch write deadline expired")
		}
		return err
	}
	page := &dispatcherpb.ListSubscriptionsRequest{SessionId: r.SessionId, AfterVersion: r.AfterVersion}
	var last *notificationspb.SubscriptionSnapshot
	caughtUp := false
	for {
		if s.Hub.Connected() {
			rows, err := s.ListSubscriptions(lease, page)
			if err != nil {
				return watchEnd(ctx, lease, err)
			}
			for _, sub := range rows.Subscriptions {
				if err := send(&dispatcherpb.WatchSubscriptionsResponse{Frame: &dispatcherpb.WatchSubscriptionsResponse_Upsert{Upsert: sub}}); err != nil {
					return watchEnd(ctx, lease, err)
				}
				page.AfterVersion = sub.Version
			}
			if len(rows.Subscriptions) > 0 {
				continue
			}
			if r.IncludeProviderStatus {
				data, err := s.Store.ProviderStatuses(lease, r.SessionId, reader)
				if err != nil {
					return watchEnd(ctx, lease, apiError(ctx, err))
				}
				snapshot := new(notificationspb.SubscriptionSnapshot)
				for _, b := range data {
					view := new(notificationspb.Subscription)
					if err := proto.Unmarshal(b, view); err != nil {
						return rpcerror.Fail(ctx, codes.DataLoss, "invalid provider status", err)
					}
					snapshot.Subscriptions = append(snapshot.Subscriptions, view)
				}
				if !proto.Equal(last, snapshot) {
					if err := send(&dispatcherpb.WatchSubscriptionsResponse{Frame: &dispatcherpb.WatchSubscriptionsResponse_ProviderStatus{ProviderStatus: snapshot}}); err != nil {
						return watchEnd(ctx, lease, err)
					}
					last = snapshot
				}
			}
			if !caughtUp {
				if err := send(&dispatcherpb.WatchSubscriptionsResponse{Frame: &dispatcherpb.WatchSubscriptionsResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}); err != nil {
					return watchEnd(ctx, lease, err)
				}
				caughtUp = true
			}
		}
		select {
		case <-lease.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (s *Service) ReportProviderStatus(ctx context.Context, request *dispatcherpb.ReportProviderStatusRequest) (*dispatcherpb.ReportProviderStatusResponse, error) {
	r := request.GetSubscription()
	caller, err := providerCaller(ctx)
	if err != nil {
		return nil, err
	}
	id, err := providerSubscriptionID(r.GetId())
	if err != nil {
		return nil, err
	}
	// Only diagnostics cross the provider boundary. Never let a reporter set
	// session, ownership, lifecycle or mutation fields.
	view := &notificationspb.Subscription{
		Id: r.Id, Source: r.Source, LastSuccessAt: r.LastSuccessAt, ErrorKind: r.ErrorKind, Error: r.Error, ErrorSince: r.ErrorSince, ErrorObservedAt: r.ErrorObservedAt,
		RetryAt: r.RetryAt, Github: r.Github, NextSourceCheckAt: r.NextSourceCheckAt,
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(view)
	if err != nil || len(data) > 32768 {
		return nil, status.Error(codes.InvalidArgument, "invalid provider diagnostics")
	}
	err = s.Store.ReportProviderStatus(ctx, id, caller, data)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "active assignment not found")
	}
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.ReportProviderStatusResponse{}, nil
}
