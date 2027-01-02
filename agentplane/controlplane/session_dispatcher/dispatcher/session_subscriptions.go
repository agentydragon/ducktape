package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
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
func (s *Service) sessionSnapshot(ctx context.Context, recipient *identitypb.Identity, target *store.Session, previous *dispatcherpb.SessionStatus, lastObservedTurnID string, interests []notificationspb.SessionEventName) ([]byte, *dispatcherpb.SessionStatus, error) {
	if !s.canWatchSession(recipient, target.ExecutionIdentity) {
		return nil, nil, nil
	}
	current, err := s.describeSession(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	comparison := proto.CloneOf(current.Status)
	if activity := comparison.Activity; activity != nil {
		activity.RecordedAt = nil
	}
	if wake := comparison.WakeAssessment; wake != nil {
		wake.ObservedAt = nil
		wake.RetryAt = nil
	}
	events := matchingSessionEvents(previous, comparison, lastObservedTurnID, interests)
	if len(events) == 0 {
		return nil, comparison, nil
	}
	// Keep the complete authorized Session in the entry. Its comparison is stored separately.
	payload, err := protojson.Marshal(&dispatcherpb.SessionSubscriptionSnapshot{Session: current, Events: events})
	return payload, comparison, err
}

// matchingSessionEvents compares successive normalized observations. Turns
// compare the last observed activity, skipping gaps. New watches can report an
// already closed or failed Session, but an active turn alone is not a start.
func matchingSessionEvents(previous, current *dispatcherpb.SessionStatus, lastObservedTurnID string, interests []notificationspb.SessionEventName) []notificationspb.SessionEventName {
	if proto.Equal(previous, current) {
		return nil
	}
	// CLEANUP(added 2027-01-02): Remove after CreateSubscription requires interests
	// and all stored empty Session interest lists have been backfilled.
	if len(interests) == 0 {
		interests = []notificationspb.SessionEventName{notificationspb.SessionEventName_SESSION_EVENT_NAME_STATUS_CHANGED}
	}
	var matched []notificationspb.SessionEventName
	add := func(event notificationspb.SessionEventName) {
		if slices.Contains(interests, event) {
			matched = append(matched, event)
		}
	}
	if activity := current.GetActivity().GetObserved(); previous != nil && activity != nil {
		newTurnID := activity.GetActiveTurnId()
		if lastObservedTurnID != newTurnID {
			if newTurnID != "" {
				add(notificationspb.SessionEventName_SESSION_EVENT_NAME_TURN_STARTED)
			}
			if lastObservedTurnID != "" {
				add(notificationspb.SessionEventName_SESSION_EVENT_NAME_TURN_ENDED)
			}
		}
	}
	if (current.GetAdmission() == dispatcherpb.SessionStatus_ADMISSION_CLOSED && previous.GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED) ||
		(current.GetArchived() && !previous.GetArchived()) {
		add(notificationspb.SessionEventName_SESSION_EVENT_NAME_CLOSED)
	}
	if sessionFailureChanged(previous, current) {
		add(notificationspb.SessionEventName_SESSION_EVENT_NAME_FAILED)
	}
	add(notificationspb.SessionEventName_SESSION_EVENT_NAME_STATUS_CHANGED)
	return matched
}

func sessionFailureChanged(previous, current *dispatcherpb.SessionStatus) bool {
	before, after := previous.GetActivity().GetObserved(), current.GetActivity().GetObserved()
	oldEnv, newEnv := before.GetEnvironmentHosted(), after.GetEnvironmentHosted()
	oldCentral, newCentral := before.GetCentralSamplerV1(), after.GetCentralSamplerV1()
	oldHarness, newHarness := oldEnv.GetHarness(), newEnv.GetHarness()
	return (current.GetMaterialization() == dispatcherpb.SessionStatus_MATERIALIZATION_FAILED && previous.GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_FAILED) ||
		(current.GetRequiredEnvironment() == dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED && previous.GetRequiredEnvironment() != dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED) ||
		setupFailed(oldEnv.GetSetup(), newEnv.GetSetup()) ||
		setupFailed(oldCentral.GetSetup(), newCentral.GetSetup()) ||
		(newCentral.GetBlocked() != nil && !proto.Equal(oldCentral.GetBlocked(), newCentral.GetBlocked())) ||
		(newHarness != nil && newHarness.FailureCursor != nil &&
			(oldHarness == nil || oldHarness.FailureCursor == nil || oldHarness.GetFailureCursor() != newHarness.GetFailureCursor()))
}

func setupFailed(before, after sessionpb.SetupState) bool {
	return before != after && (after == sessionpb.SetupState_SETUP_STATE_FAILED || after == sessionpb.SetupState_SETUP_STATE_INTERRUPTED)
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
			snapshot := func(recipient *identitypb.Identity, target *store.Session, previous *dispatcherpb.SessionStatus, lastObservedTurnID string, interests []notificationspb.SessionEventName) ([]byte, *dispatcherpb.SessionStatus, error) {
				return s.sessionSnapshot(ctx, recipient, target, previous, lastObservedTurnID, interests)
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
