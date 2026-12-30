package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// TODO: If Sessions can rebind Identities, decide whether a change on either side
// should invalidate existing watches or restrict access to previously queued snapshots.

// The recipient is the execution Identity recorded on the receiving Session.
// The internal provider's own privileges never enter the access check.
func (s *Service) canWatchSession(recipient, target *identitypb.Identity) bool {
	if recipient.GetUid() == "" || target.GetUid() == "" {
		return false
	}
	if recipient.Uid == target.Uid {
		return true
	}
	return s.PolicyReady != nil && s.PolicyReady() == nil &&
		sessionaccess.Resolve(s.SessionRules, identityKey(recipient)).Allows(identityKey(target), sessionaccess.Read)
}

func (s *Service) authorizeSessionWatch(ctx context.Context, owner store.IdentityCaller, recipient, target string) error {
	if recipient == target {
		return status.Error(codes.InvalidArgument, "a Session cannot watch itself")
	}
	row, err := s.Store.GetSession(ctx, target)
	if err != nil {
		return apiError(err)
	}
	if !s.canWatchSession(owner.Identity, row.ExecutionIdentity) {
		// Do not distinguish an inaccessible Session from a missing one.
		return apiError(store.ErrNotFound)
	}
	return nil
}

// Preserve the complete WatchSessions snapshot in the inbox. Only compare
// status, excluding observation times and retry deadlines.
func (s *Service) sessionSnapshot(ctx context.Context, recipient *identitypb.Identity, target *store.Session, previous *dispatcherpb.SessionStatus) ([]byte, *dispatcherpb.SessionStatus, error) {
	if !s.canWatchSession(recipient, target.ExecutionIdentity) {
		return nil, nil, nil
	}
	current, err := s.describeSession(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	comparison := proto.CloneOf(current.Status)
	comparison.Activity.RecordedAt = nil
	if wake := comparison.WakeAssessment; wake != nil {
		wake.ObservedAt = nil
		wake.RetryAt = nil
	}
	if proto.Equal(comparison, previous) {
		return nil, comparison, nil
	}
	// Inbox payloads are user-facing. The store persists the binary comparison independently.
	payload, err := protojson.Marshal(current)
	return payload, comparison, err
}

// RunSessionSubscriptions is the internal sessions provider. The two signals
// are invalidations only. A fresh read covers startup, reconnect and commits
// during pagination. The lease tick also retries after policy recovery.
func (s *Service) RunSessionSubscriptions(ctx context.Context) error {
	sessions, stopSessions, err := s.Hub.SubscribeKey(store.SessionNotifyChannel, "all")
	if err != nil {
		return err
	}
	defer stopSessions()
	assignments, stopAssignments, err := s.Hub.SubscribeKey(store.ProviderNotifyChannel, "sessions")
	if err != nil {
		return err
	}
	defer stopAssignments()
	retry := time.NewTicker(s.WatchLease)
	defer retry.Stop()
	for {
		var policy <-chan struct{}
		if s.SessionRules != nil {
			policy = s.SessionRules.Changed()
		}
		if err := s.reconcileSessionSubscriptions(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Session subscriptions unavailable, retrying", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-sessions:
		case <-assignments:
		case <-policy:
		case <-retry.C:
		}
	}
}

func (s *Service) reconcileSessionSubscriptions(ctx context.Context) error {
	caller := store.ServiceCaller{SPIFFEID: peertls.SessionsURI}
	after := uuid.Nil.String()
	var deliveryErr error
	for {
		rows, err := s.Store.SessionSubscriptionsDue(ctx, after, mailboxReadPage, caller)
		if err != nil {
			return err
		}
		for _, row := range rows {
			after = row.SubscriptionID
			snapshot := func(recipient *identitypb.Identity, target *store.Session, previous *dispatcherpb.SessionStatus) ([]byte, *dispatcherpb.SessionStatus, error) {
				return s.sessionSnapshot(ctx, recipient, target, previous)
			}
			if err := s.Store.DeliverSessionSnapshot(ctx, row.SessionID, row.SubscriptionID, caller, snapshot); err != nil {
				// A broken assignment must not starve the rest of the page.
				deliveryErr = errors.Join(deliveryErr, err)
			}
		}
		if len(rows) < mailboxReadPage {
			return deliveryErr
		}
	}
}
