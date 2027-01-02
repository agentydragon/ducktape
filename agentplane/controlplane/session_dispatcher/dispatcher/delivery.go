package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/sethvargo/go-retry"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/util/workqueue"
)

const deliveryWorkerCount = 4

type retryState struct {
	workID string
	until  time.Time
}

// EnvironmentCatalog must return a complete listing after synchronization. It also
// drives the live sender's name->UID lookup; it does not derive session identity
// from History or a process-local runner list.
type EnvironmentCatalog interface {
	EnvironmentSnapshotReader
	ListEnvironments(context.Context) ([]EnvironmentSnapshot, error)
	// CurrentEnvironmentUIDs performs an uncached, complete API read. Call it after
	// collecting stored deletion candidates; cached absence cannot authorize cleanup.
	CurrentEnvironmentUIDs(context.Context) (map[string]struct{}, error)
	// WatchEnvironments hands each add/update/delete directly to enqueue, including relist deletions.
	WatchEnvironments(enqueue func(EnvironmentKey)) (func(), error)
	// EnvironmentExists checks the exact UID against the API server, never cached absence.
	EnvironmentExists(context.Context, EnvironmentKey) (bool, error)
	WaitSynced(context.Context) bool
}

// EnvironmentKey addresses one incarnation; an empty key is reserved for a full resync.
type EnvironmentKey struct{ UID string }

// WakeRequester asks Environments to wake an Environment at the generation a delivery observed, for the requester the
// row is attributed to: the Identity it acted as or the service actor. Environments decides the wake.
type WakeRequester interface {
	RequestWake(context.Context, *environmentpb.WakeEnvironmentRequest) (*environmentlifecyclepb.WakeAssessment, error)
}

type SessionDelivery interface {
	SessionCommandDelivery
	CreateSession(context.Context, EnvironmentSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error
}

type DeliveryWorker struct {
	SessionRules  *reader.Index[sessionaccess.Rule]
	PolicyReady   func() error
	IdentityNames func(string) (auth.Identity, bool, error)
	Store         *store.Store
	Catalog       EnvironmentCatalog
	Wake          WakeRequester
	Delivery      SessionDelivery
	Hub           *wakeups.Hub
	Logger        *slog.Logger
	// Claims releases the Identity claims of the Sessions a deleted Environment ends; nil when `identity_claims` is disabled.
	Claims *SessionClaims
	// Ready closes after the first complete inventory and pending-work scan.
	// Each queued Session recovers under its own lease before processing its head.
	Ready chan struct{}
	// ownsHub is set only for the dedicated listener created by NewDeliveryWorker.
	// An injected production Hub remains owned by the process that shares it.
	ownsHub bool

	mu      sync.Mutex
	refused map[string]string
	queue   workqueue.TypedRateLimitingInterface[string]
	limiter workqueue.TypedRateLimiter[string]
	// A delayed item can be added early by a database notification. The worker
	// still checks readiness before honoring a persisted wake retry time.
	retries map[string]retryState
}

// NewDeliveryWorker requires the live Identity view before starting delivery.
func NewDeliveryWorker(worker *DeliveryWorker) (*DeliveryWorker, error) {
	if worker.IdentityNames == nil {
		return nil, errors.New("Dispatcher delivery Identity lookup is required")
	}
	return worker, nil
}

func (w *DeliveryWorker) init() {
	if w.Logger == nil {
		w.Logger = slog.Default()
	}
	w.refused = map[string]string{}
	w.limiter = workqueue.NewTypedItemExponentialFailureRateLimiter[string](500*time.Millisecond, 30*time.Second)
	w.queue = workqueue.NewTypedRateLimitingQueue(w.limiter)
	w.retries = map[string]retryState{}
}

func (w *DeliveryWorker) Run(ctx context.Context) error {
	if w.ownsHub {
		defer w.Hub.Close()
	}
	if w.Store == nil || w.Catalog == nil || w.Wake == nil || w.Delivery == nil || w.Hub == nil {
		return errors.New("dispatcher delivery dependencies are required")
	}
	ctx, cancel := context.WithCancel(ctx)
	w.init()
	reconciles := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[EnvironmentKey]())
	var workers sync.WaitGroup
	defer func() { cancel(); w.queue.ShutDown(); reconciles.ShutDown(); workers.Wait() }()
	changed, stopPayloads, err := w.Hub.SubscribePayload(store.NotifyChannel, w.enqueue)
	if err != nil {
		return err
	}
	defer stopPayloads()
	stopEnvironments, err := w.Catalog.WatchEnvironments(func(key EnvironmentKey) { reconciles.Add(key) })
	if err != nil {
		return err
	}
	defer stopEnvironments()
	if !w.Catalog.WaitSynced(ctx) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New("Environment inventory did not synchronize")
	}
	for range deliveryWorkerCount {
		workers.Go(func() { w.runQueue(ctx) })
	}
	workers.Go(func() {
		var ready sync.Once
		for {
			key, shutdown := reconciles.Get()
			if shutdown {
				return
			}
			func() {
				defer reconciles.Done(key)
				if ctx.Err() != nil {
					return
				}
				var err error
				if key.UID == "" {
					err = w.reconcile(ctx)
				} else {
					err = w.reconcileEnvironment(ctx, key)
				}
				if err != nil {
					w.Logger.Warn("dispatcher reconciliation unavailable; retrying", "environment_uid", key.UID, "error", err)
					reconciles.AddRateLimited(key)
					return
				}
				reconciles.Forget(key)
				if key.UID == "" && w.Ready != nil {
					ready.Do(func() { close(w.Ready) })
				}
			}()
		}
	})
	// Subscribe before scanning: commits during the scan remain keyed in the queue.
	reconciles.Add(EnvironmentKey{})
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
			// LISTEN is re-established before lib/pq signals the recovery snapshot.
			if w.Hub.Connected() {
				reconciles.Add(EnvironmentKey{})
			}
		}
	}
}

func (w *DeliveryWorker) reconcileEnvironment(ctx context.Context, key EnvironmentKey) error {
	sessions, err := w.Store.EnvironmentSessions(ctx, key.UID)
	if err != nil {
		return err
	}
	// Freeze the candidate UID before the authoritative API read. A stale informer
	// cannot authorize deletion, including when a same-name replacement is live.
	live, err := w.Catalog.EnvironmentExists(ctx, key)
	if err != nil {
		return err
	}
	if !live {
		return w.endEnvironment(ctx, key.UID)
	}
	for _, id := range sessions {
		w.enqueue(id)
	}
	return nil
}

// endEnvironment releases only claims no longer needed after detachment. A crash
// or failure between the two leaves the claims for the next claim sync.
func (w *DeliveryWorker) endEnvironment(ctx context.Context, environmentUID string) error {
	if err := w.Store.EndEnvironment(ctx, environmentUID); err != nil {
		return err
	}
	if w.Claims == nil {
		return nil
	}
	ended, err := w.Store.ListEnvironmentSessionClaims(ctx, environmentUID)
	if err != nil {
		slog.Warn("list ended Sessions to release their claims; the next sync repairs them", "environment_uid", environmentUID, "error", err)
		return nil
	}
	w.Claims.Release(ctx, ended)
	return nil
}

func (w *DeliveryWorker) reconcile(ctx context.Context) (result error) {
	ctx, span := observability.Start(ctx, "Dispatcher Reconcile")
	defer func() { observability.End(span, result) }()
	listCtx, listSpan := observability.Start(ctx, "Dispatcher Reconcile Environment Inventory")
	environments, err := w.Catalog.ListEnvironments(listCtx)
	observability.End(listSpan, err)
	if err != nil {
		return err
	}
	byUID := make(map[string]EnvironmentSnapshot, len(environments))
	liveUID := make(map[string]struct{}, len(environments))
	for _, environment := range environments {
		byUID[environment.UID] = environment
		liveUID[environment.UID] = struct{}{}
	}
	listCtx, listSpan = observability.Start(ctx, "Dispatcher Reconcile Stored Environments")
	storedUID, err := w.Store.ListEnvironmentUIDs(listCtx)
	observability.End(listSpan, err)
	if err != nil {
		return err
	}
	var candidates []string
	for uid := range storedUID {
		if _, live := liveUID[uid]; !live {
			candidates = append(candidates, uid)
		}
	}
	if len(candidates) > 0 {
		// A new environment can appear after the cached scan but before its session
		// reaches PostgreSQL. Confirm absence only after freezing that candidate set.
		currentUIDs, err := w.Catalog.CurrentEnvironmentUIDs(ctx)
		if err != nil {
			return err
		}
		for _, uid := range candidates {
			if _, live := currentUIDs[uid]; !live {
				if err := w.endEnvironment(ctx, uid); err != nil {
					return err
				}
			}
		}
	}
	// Include in-flight work: it has no runnable head until a successor takes its Session lease.
	sessions, err := w.Store.SessionsWithPendingWork(ctx)
	if err != nil {
		return err
	}
	for _, session := range sessions {
		if _, live := byUID[session.EnvironmentUID]; live || session.EnvironmentUID == "" {
			w.enqueue(session.SessionID)
		}
	}
	return nil
}

func (w *DeliveryWorker) enqueue(sessionID string) {
	retry := w.retryFor(sessionID)
	if delay := time.Until(retry.until); delay > 0 {
		w.queue.AddAfter(sessionID, delay)
	} else {
		w.queue.Add(sessionID)
	}
}

func (w *DeliveryWorker) runQueue(ctx context.Context) {
	for {
		sessionID, shutdown := w.queue.Get()
		if shutdown {
			return
		}
		func() {
			defer w.queue.Done(sessionID)
			if ctx.Err() != nil {
				return
			}
			if err := w.processSession(ctx, sessionID); err != nil && ctx.Err() == nil {
				w.Logger.Warn("dispatcher session delivery unavailable; retrying", "session_id", sessionID, "error", err)
				w.backoff(sessionID, w.workFor(sessionID))
			}
		}()
	}
}

func (w *DeliveryWorker) retryFor(sessionID string) retryState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.retries[sessionID]
}

func (w *DeliveryWorker) workFor(sessionID string) string {
	return w.retryFor(sessionID).workID
}

func (w *DeliveryWorker) processSession(ctx context.Context, sessionID string) (result error) {
	ctx, span := observability.Start(ctx, "Dispatcher Process Session", trace.WithAttributes(attribute.String("session.id", sessionID)))
	defer func() { observability.End(span, result) }()
	acquired, err := w.Store.AcquireSessionLease(ctx, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	var held *lease.HeldError
	if errors.As(err, &held) {
		w.queue.AddAfter(sessionID, time.Until(held.Until))
		return nil
	}
	if err != nil {
		return err
	}
	owner := *acquired
	ctx, cancel := context.WithCancel(ctx)
	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		ticker := time.NewTicker(store.LeaseRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := w.Store.RenewSessionLease(ctx, owner); err != nil {
					w.Logger.Warn("Session delivery lease lost", "session_id", sessionID, "error", err)
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-renewed
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer releaseCancel()
		result = errors.Join(result, w.Store.ReleaseSessionLease(releaseCtx, owner))
	}()
	stored, err := w.Store.GetSession(ctx, sessionID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// A delayed enqueue may outlive the Environment, even after a same-name replacement.
	if stored.EnvironmentDeletedAt != nil {
		w.clearRetry(sessionID)
		return nil
	}
	var environment EnvironmentSnapshot
	if stored.EnvironmentUID != "" {
		snapshot, live, err := w.Catalog.GetEnvironmentSnapshot(ctx, stored.EnvironmentUID)
		if err != nil || !live || snapshot.UID != stored.EnvironmentUID {
			return err
		}
		environment = snapshot
	}
	if stored.PlacementGeneration != owner.PlacementGeneration {
		return nil
	}
	environment.PlacementGeneration = owner.PlacementGeneration
	current, err := w.Store.RecoverSession(ctx, owner)
	if err != nil || !current {
		return err
	}
	// A closed Session's queue is held; only the turn it is running is stopped.
	if stored.ClosedAt != nil {
		return w.abortClosedTurn(ctx, stored, environment)
	}
	session, head, err := w.Store.SessionHead(ctx, sessionID)
	if err != nil {
		return err
	}
	if session == nil && head == nil {
		w.clearRetry(sessionID)
		return nil
	}
	workID := "session:" + sessionID
	if head != nil {
		workID = head.CommandID
	}
	w.mu.Lock()
	if previous := w.retries[sessionID].workID; previous != "" && previous != workID {
		delete(w.retries, sessionID)
		w.queue.Forget(sessionID)
	}
	w.mu.Unlock()
	queuedSession := session
	principalSession := session
	if principalSession == nil {
		principalSession, err = w.Store.GetSession(ctx, sessionID)
		if errors.Is(err, store.ErrNotFound) {
			principalSession = nil
		} else if err != nil {
			return err
		}
	}
	// Attributed dispatch rows without a Session are retained as historical receipts, not executable work.
	if principalSession == nil {
		return nil
	}
	if head != nil && (principalSession.State == store.SessionFailedState || principalSession.State == store.SessionUnknownState) {
		return w.Store.NoteWaiting(ctx, head.CommandID, owner, "session_unconfirmed")
	}
	identity, err := w.executionCurrent(ctx, principalSession, environment)
	if err != nil {
		return err
	}
	if identity == nil {
		return w.failExecutionIdentity(ctx, principalSession, head, owner)
	}
	if queuedSession != nil {
		ready, err := w.prepareSession(ctx, queuedSession, environment, owner)
		if err != nil || !ready {
			return err
		}
		if w.deliverSession(ctx, queuedSession, environment, owner) {
			w.enqueue(sessionID)
		}
	} else {
		if allowed, err := w.checkControl(ctx, head, owner, principalSession); !allowed || err != nil {
			return err
		}
		ready, err := w.prepareDispatch(ctx, head, environment, owner)
		if err != nil || !ready {
			return err
		}
		if w.deliverCommand(ctx, head, environment, owner, principalSession) {
			w.enqueue(sessionID)
		}
	}
	return nil
}

func (w *DeliveryWorker) executionIdentity(ctx context.Context, environment EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	reader, ok := w.Catalog.(ExecutionIdentityReader)
	if !ok {
		return nil, false, errors.New("Environment execution Identity reader unavailable")
	}
	return reader.GetExecutionIdentity(ctx, environment)
}

// executionCurrent returns the exact live Identity for a Session. On a Session
// with an Environment it also checks that the Environment still names that Identity.
func (w *DeliveryWorker) executionCurrent(ctx context.Context, session *store.Session, environment EnvironmentSnapshot) (*identitypb.Identity, error) {
	if session.EnvironmentUID == "" {
		identity, err := lookupSessionIdentity(ctx, w.IdentityNames, session.ExecutionIdentity.GetUid())
		if status.Code(err) == codes.FailedPrecondition {
			return nil, nil
		}
		return identity, err
	}
	identity, found, err := w.executionIdentity(ctx, environment)
	if err != nil || !found || !store.SameIdentity(identity, session.ExecutionIdentity) {
		return nil, err
	}
	return identity, nil
}

func (w *DeliveryWorker) failExecutionIdentity(ctx context.Context, session *store.Session, head *store.Dispatch, owner store.SessionOwner) error {
	reason := "execution_identity_changed"
	if session.EnvironmentUID == "" {
		reason = "execution_identity_deleted"
	}
	if head == nil {
		_, err := w.Store.SettleSession(ctx, session.SessionID, owner, []dispatcherpb.SessionStatus_Materialization{store.SessionWaitingState}, store.SessionFailedState, reason)
		if err == nil {
			w.clearRetry(session.SessionID)
		}
		return err
	}
	_, err := w.Store.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.FailedState, reason, nil)
	if err == nil {
		w.clearRetry(head.SessionID)
	}
	return err
}

func (w *DeliveryWorker) clearRetry(sessionID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.retries, sessionID)
	w.queue.Forget(sessionID)
}

func (w *DeliveryWorker) backoff(sessionID, workID string) {
	delay := w.limiter.When(sessionID)
	w.setRetry(sessionID, workID, delay)
}

func (w *DeliveryWorker) setRetry(sessionID, workID string, after time.Duration) {
	w.mu.Lock()
	w.retries[sessionID] = retryState{workID: workID, until: time.Now().Add(after)}
	w.mu.Unlock()
	w.queue.AddAfter(sessionID, after)
}

func (w *DeliveryWorker) refusedHere(uid, incarnation string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	previous, refused := w.refused[uid]
	if !refused {
		return false
	}
	if previous == incarnation {
		return true
	}
	delete(w.refused, uid)
	return false
}

func (w *DeliveryWorker) markRefused(uid, incarnation string) {
	w.mu.Lock()
	w.refused[uid] = incarnation
	w.mu.Unlock()
}

func (w *DeliveryWorker) deliveryFailure(sessionID, workID, uid, incarnation string, err error) (dispatcherpb.DeliveryState, string) {
	grpcStatus, okay := status.FromError(err)
	if !okay {
		w.backoff(sessionID, workID)
		return store.QueueState, "runner_unreachable: " + err.Error()
	}
	switch grpcStatus.Code() {
	case codes.Aborted:
		w.markRefused(uid, incarnation)
		return store.QueueState, "runner_refused_work"
	case codes.Unavailable, codes.DeadlineExceeded:
		w.backoff(sessionID, workID)
		return store.QueueState, fmt.Sprintf("runner_unreachable: %s: %s", grpcStatus.Code(), grpcStatus.Message())
	}
	return store.FailedState, fmt.Sprintf("runner %s: %s", grpcStatus.Code(), grpcStatus.Message())
}

// refusal reports the codes a HarnessHost command RPC returns only when the call admitted nothing.
// gRPC itself returns the others after a server may have acted, for example ResourceExhausted
// for a reply over the receive limit.
func refusal(code codes.Code) bool {
	switch code {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange, codes.NotFound, codes.AlreadyExists,
		codes.PermissionDenied, codes.Unauthenticated, codes.Unimplemented:
		return true
	}
	return false
}

// The central sampler may validate mutable configuration before checking an earlier reservation.
// A later validation failure therefore cannot prove that an earlier timed-out attempt did not commit.
func (w *DeliveryWorker) sessionFailure(session *store.Session, environment EnvironmentSnapshot, err error) (dispatcherpb.SessionStatus_Materialization, string, *status.Status) {
	key := "session:" + session.SessionID
	switch status.Code(err) {
	case codes.InvalidArgument, codes.AlreadyExists:
		if session.Placement == placement.CentralSampler {
			return store.SessionUnknownState, "session_materialization_unconfirmed: " + err.Error(), nil
		}
		rejection := status.Convert(err)
		return store.SessionFailedState, fmt.Sprintf("runner %s: %s", rejection.Code(), rejection.Message()), rejection
	case codes.Aborted, codes.Unavailable, codes.DeadlineExceeded:
		// Reconcile the same Runtime reservation; native preparation waits for work.
		state, reason := w.deliveryFailure(session.SessionID, key, session.EnvironmentUID, environment.Incarnation, err)
		return sessionMaterializationFromDelivery(state), reason, nil
	default:
		return store.SessionUnknownState, "session_materialization_unconfirmed: " + err.Error(), nil
	}
}

func sessionMaterializationFromDelivery(state dispatcherpb.DeliveryState) dispatcherpb.SessionStatus_Materialization {
	switch state {
	case store.QueueState:
		return store.SessionWaitingState
	case store.FailedState:
		return store.SessionFailedState
	default:
		panic("unexpected Session delivery failure state: " + state.String())
	}
}

func (w *DeliveryWorker) retryStorage(ctx context.Context, fn func() error) {
	backoff := retry.WithCappedDuration(30*time.Second, retry.NewExponential(500*time.Millisecond))
	_ = retry.Do(ctx, backoff, func(context.Context) error {
		if err := fn(); err != nil {
			w.Logger.Warn("dispatcher settlement unavailable; retrying", "error", err)
			return retry.RetryableError(err)
		}
		return nil
	})
}

func (w *DeliveryWorker) deliverCommand(ctx context.Context, head *store.Dispatch, environment EnvironmentSnapshot, owner store.SessionOwner, session *store.Session) bool {
	if session == nil {
		return false
	}
	ctx = observability.WithTraceparent(ctx, head.Traceparent)
	ctx, span := observability.Start(
		ctx, "Dispatcher Deliver Command",
		trace.WithAttributes(
			attribute.String("session.id", head.SessionID),
			attribute.String("environment.name", environment.Name),
			attribute.String("environment.uid", environment.UID),
		),
	)
	defer span.End()
	current, identityErr := w.executionCurrent(ctx, session, environment)
	if identityErr != nil {
		w.retryStorage(ctx, func() error {
			return w.Store.NoteWaiting(ctx, head.CommandID, owner, "execution_identity_unavailable")
		})
		w.backoff(head.SessionID, head.CommandID)
		return true
	}
	if current == nil {
		w.retryStorage(ctx, func() error {
			return w.failExecutionIdentity(ctx, session, head, owner)
		})
		return true
	}
	if allowed, err := w.checkControl(ctx, head, owner, session); !allowed || err != nil {
		if err != nil {
			w.Logger.Error("cannot check Session control", "error", err)
			w.backoff(head.SessionID, head.CommandID)
		}
		return true
	}
	claimed, err := w.Store.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.DeliveringState, "", nil)
	if err != nil {
		span.SetStatus(otelcodes.Error, "dispatch claim failed")
		w.Logger.Error("cannot claim queued dispatch", "command_id", head.CommandID, "error", err)
		w.backoff(head.SessionID, head.CommandID)
		return false
	}
	if claimed == nil {
		return false
	}
	var marked bool
	w.retryStorage(ctx, func() error {
		var err error
		marked, err = w.Store.MarkDeliveryAttempt(ctx, head.CommandID, owner)
		return err
	})
	if !marked || ctx.Err() != nil {
		return false
	}
	admission, callErr := w.Delivery.Deliver(ctx, environment, head.SessionID, head.Command)
	if callErr != nil {
		span.SetStatus(otelcodes.Error, "runner delivery failed")
	}
	state, reason := store.AdmittedState, ""
	if callErr != nil {
		state, reason = w.deliveryFailure(head.SessionID, head.CommandID, head.EnvironmentUID, environment.Incarnation, callErr)
		// A refusal proves only that this call admitted nothing; an earlier attempt may have.
		if state == store.FailedState && (claimed.DeliveryAttempted || !refusal(status.Code(callErr))) {
			state = store.UnknownState
		}
	}
	w.retryStorage(ctx, func() error {
		_, err := w.Store.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{store.DeliveringState}, state, reason, admission)
		return err
	})
	if state != store.QueueState {
		w.clearRetry(head.SessionID)
	}
	return true
}

func (w *DeliveryWorker) deliverSession(ctx context.Context, session *store.Session, environment EnvironmentSnapshot, owner store.SessionOwner) bool {
	ctx = observability.WithTraceparent(ctx, session.Traceparent)
	ctx, span := observability.Start(
		ctx, "Dispatcher Deliver Session",
		trace.WithAttributes(
			attribute.String("session.id", session.SessionID),
			attribute.String("environment.name", environment.Name),
			attribute.String("environment.uid", environment.UID),
		),
	)
	defer span.End()
	key := "session:" + session.SessionID
	current, identityErr := w.executionCurrent(ctx, session, environment)
	if identityErr != nil {
		w.retryStorage(ctx, func() error {
			return w.Store.NoteSessionWaiting(ctx, session.SessionID, owner, "execution_identity_unavailable")
		})
		w.backoff(session.SessionID, key)
		return true
	}
	if current == nil {
		w.retryStorage(ctx, func() error {
			return w.failExecutionIdentity(ctx, session, nil, owner)
		})
		return true
	}
	// The claim is ordered with admission changes and may be followed by a
	// CreateSession RPC even if a close commits before the host receives it.
	claimed, err := w.Store.SettleSession(ctx, session.SessionID, owner, []dispatcherpb.SessionStatus_Materialization{store.SessionWaitingState}, store.SessionInProgressState, "")
	if err != nil {
		span.SetStatus(otelcodes.Error, "Session claim failed")
		w.Logger.Error("cannot claim queued session", "session_id", session.SessionID, "error", err)
		w.backoff(session.SessionID, "session:"+session.SessionID)
		return false
	}
	if claimed == nil || ctx.Err() != nil {
		return false
	}
	// The host records the Identity with its name; the Environment's live Identity supplies it.
	callErr := w.Delivery.CreateSession(ctx, environment, session.SessionID, session.Spec, session.SetupScript, store.SessionExecution{Identity: current})
	if callErr != nil {
		span.SetStatus(otelcodes.Error, "runner Session failed")
	}
	state, reason := store.SessionAcceptedState, ""
	var rejection *status.Status
	if callErr != nil {
		state, reason, rejection = w.sessionFailure(session, environment, callErr)
	}
	w.retryStorage(ctx, func() error {
		if rejection != nil {
			_, err := w.Store.RejectSession(ctx, session.SessionID, owner, []dispatcherpb.SessionStatus_Materialization{store.SessionInProgressState}, reason)
			return err
		}
		_, err := w.Store.SettleSession(ctx, session.SessionID, owner, []dispatcherpb.SessionStatus_Materialization{store.SessionInProgressState}, state, reason)
		return err
	})
	if state != store.SessionWaitingState {
		w.clearRetry(session.SessionID)
	}
	return true
}

// checkControl runs before wake and again before claiming a queued command.
// A service acting for an Identity needs the same authority as its subject.
func (w *DeliveryWorker) checkControl(ctx context.Context, head *store.Dispatch, owner store.SessionOwner, session *store.Session) (bool, error) {
	var subject *identitypb.Identity
	switch a := head.Attribution.(type) {
	case *store.IdentityAttribution:
		subject = a.Identity
	case *store.ServiceAttribution:
		subject = a.Identity
	}
	if subject == nil || store.SameIdentity(subject, session.ExecutionIdentity) {
		return true, nil
	}
	if w.PolicyReady == nil || w.PolicyReady() != nil {
		w.backoff(head.SessionID, head.CommandID)
		return false, w.Store.NoteWaiting(ctx, head.CommandID, owner, "session_policy_unavailable")
	}
	if sessionaccess.Resolve(w.SessionRules, identityKey(subject)).Allows(identityKey(session.ExecutionIdentity), sessionaccess.Control) {
		return true, nil
	}
	_, err := w.Store.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.FailedState, "session_access_revoked", nil)
	return false, err
}
