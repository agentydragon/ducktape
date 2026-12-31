// Package store stores accepted Session work before delivery. PostgreSQL is
// both the queue and the record of delivery; notifications are only invalidations.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const (
	QueueState             = dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER
	DeliveringState        = dispatcherpb.DeliveryState_DELIVERY_STATE_DELIVERING_TO_RUNNER
	AdmittedState          = dispatcherpb.DeliveryState_DELIVERY_STATE_RUNNER_ADMITTED
	FailedState            = dispatcherpb.DeliveryState_DELIVERY_STATE_FAILED
	CancelledState         = dispatcherpb.DeliveryState_DELIVERY_STATE_CANCELLED_IN_DISPATCHER
	UnknownState           = dispatcherpb.DeliveryState_DELIVERY_STATE_UNKNOWN
	SessionWaitingState    = dispatcherpb.SessionStatus_MATERIALIZATION_WAITING
	SessionInProgressState = dispatcherpb.SessionStatus_MATERIALIZATION_IN_PROGRESS
	SessionAcceptedState   = dispatcherpb.SessionStatus_MATERIALIZATION_ACCEPTED
	SessionFailedState     = dispatcherpb.SessionStatus_MATERIALIZATION_FAILED
	SessionUnknownState    = dispatcherpb.SessionStatus_MATERIALIZATION_UNKNOWN
	NotifyChannel          = "agentplane_dispatcher_dispatch"
)

var (
	ErrCommandConflict    = errors.New("command_id was used for other work")
	ErrSessionConflict    = errors.New("session_id was opened with another request")
	ErrQueueFull          = errors.New("session queue is full")
	ErrNotFound           = errors.New("dispatch not found")
	ErrNotCancellable     = errors.New("delivery already began")
	ErrNotAuthorized      = errors.New("caller does not own the Session")
	ErrEnvironmentDeleted = errors.New("environment was deleted")
	ErrSessionUnconfirmed = errors.New("Session is not confirmed")
	// ErrSessionClosed refuses new commands, mailbox appends and mailbox acknowledgements while the Session is closed.
	ErrSessionClosed   = errors.New("Session admission is closed")
	ErrSessionArchived = errors.New("Session is archived")
	// ErrHarnessStoreUnavailable refuses a first continuation or a reopen onto a HarnessStore Volume that is
	// missing, deleting or retired.
	ErrHarnessStoreUnavailable = errors.New("HarnessStore unavailable")
)

type WakePolicy struct {
	AttemptsPerCaller int64
	Window            time.Duration
	Deadline          time.Duration
}

type Store struct {
	wakePolicy      WakePolicy
	DB              *sql.DB
	QueueCap        int
	isolatedForTest bool
	q               *sqlcdb.Queries
}

func NewStore(db *sql.DB, queueCap int, policy WakePolicy) *Store {
	return &Store{DB: db, QueueCap: queueCap, wakePolicy: policy, q: sqlcdb.New(db)}
}

// NewIsolatedStoreForTest skips the Environment record check, for Dispatcher-only fixtures
// whose database holds no Environment records. It still honors the Dispatcher's ended-Environment records.
func NewIsolatedStoreForTest(db *sql.DB, queueCap int) *Store {
	s := NewStore(db, queueCap, WakePolicy{AttemptsPerCaller: 10, Window: time.Minute, Deadline: 10 * time.Minute})
	s.isolatedForTest = true
	return s
}

// transaction runs f with the queries bound to one read-write transaction.
func (s *Store) transaction(ctx context.Context, f func(*sql.Tx, *sqlcdb.Queries) error) error {
	return postgres.Transaction(ctx, s.DB, sql.TxOptions{}, func(tx *sql.Tx) error { return f(tx, s.q.WithTx(tx)) })
}

// snapshot runs f with the queries bound to one read-only snapshot.
func (s *Store) snapshot(ctx context.Context, f func(*sqlcdb.Queries) error) error {
	return postgres.ReadTransaction(ctx, s.DB, postgres.SnapshotOptions(), func(tx *sql.Tx) error { return f(s.q.WithTx(tx)) })
}

func notify(ctx context.Context, tx *sql.Tx, sessionID string) error {
	return postgres.Notify(ctx, tx, NotifyChannel, sessionID)
}

func sessionLock(ctx context.Context, q *sqlcdb.Queries, sessionID string) error {
	return q.AdvisoryXactLock(ctx, "session:"+sessionID)
}

func environmentLockKey(uid string) string {
	return "environment:" + uid
}

// lockUnendedEnvironment holds the Environment open until commit and refuses one the Dispatcher
// has ended. EndEnvironment takes the exclusive lock before recording a durable tombstone,
// so stale inventory cannot resurrect work. Acquire this before Session, command and
// ownership locks.
func lockUnendedEnvironment(ctx context.Context, q *sqlcdb.Queries, environmentUID string) error {
	if err := q.AdvisoryXactLockShared(ctx, environmentLockKey(environmentUID)); err != nil {
		return err
	}
	deleted, err := q.EnvironmentDeleted(ctx, environmentUID)
	if err != nil {
		return err
	}
	if deleted {
		return ErrEnvironmentDeleted
	}
	return nil
}

// lockLiveEnvironment admits new work. Beyond lockUnendedEnvironment, it refuses an Environment whose
// Environment record is gone or marked for deletion, so admission stops when teardown starts.
func (s *Store) lockLiveEnvironment(ctx context.Context, q *sqlcdb.Queries, environmentUID string) error {
	if err := lockUnendedEnvironment(ctx, q, environmentUID); err != nil {
		return err
	}
	if s.isolatedForTest {
		return nil
	}
	// FOR SHARE also conflicts with non-key updates to the deletion timestamp.
	// Hold the row through admission, never across a Runtime call.
	if _, err := q.LockEnvironmentRecord(ctx, environmentUID); errors.Is(err, sql.ErrNoRows) {
		return ErrEnvironmentDeleted
	} else if err != nil {
		return err
	}
	// A concurrent writer replaces the spec under the parent lock. Use a new
	// READ COMMITTED snapshot after any wait: a join in the locking query
	// could still see the old spec. Missing projections are storage errors,
	// not proof of deletion (which would permanently cancel work).
	deleted, err := q.EnvironmentDeleteRequested(ctx, environmentUID)
	if err != nil {
		return fmt.Errorf("read Environment deletion state: %w", err)
	}
	if deleted {
		return ErrEnvironmentDeleted
	}
	return nil
}

func Wire(message proto.Message) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(message)
}

func wireOptional(message proto.Message) ([]byte, error) {
	if message == nil {
		return nil, nil
	}
	return Wire(message)
}

// deliveryBlocker reads a stored blocker kind; NULL is no blocker.
func deliveryBlocker(kind sql.NullInt32) *environmentpb.DeliveryBlocker {
	if !kind.Valid {
		return nil
	}
	return &environmentpb.DeliveryBlocker{Kind: environmentpb.DeliveryBlockerKind(kind.Int32)}
}

// deliveryBlockerKind stores a blocker as its kind. A blocker of unset kind blocks nothing and stores NULL.
func deliveryBlockerKind(blocker *environmentpb.DeliveryBlocker) sql.NullInt32 {
	kind := blocker.GetKind()
	return sql.NullInt32{Int32: int32(kind), Valid: kind != environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_UNSPECIFIED}
}

func unmarshalWakeAssessment(data []byte) (*environmentpb.WakeAssessment, error) {
	result := &environmentpb.WakeAssessment{}
	if len(data) == 0 {
		result.State = environmentpb.WakeState_WAKE_STATE_NOT_EVALUATED
		return result, nil
	}
	if err := proto.Unmarshal(data, result); err != nil {
		return nil, fmt.Errorf("decode wake assessment: %w", err)
	}
	return result, nil
}

func initialWakeAssessment() *environmentpb.WakeAssessment {
	return &environmentpb.WakeAssessment{State: environmentpb.WakeState_WAKE_STATE_NOT_EVALUATED}
}

func nullIfEmpty(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func optionalString(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func optionalTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// uuidText is the canonical text of a nullable uuid column, empty when NULL.
func uuidText(u *uuid.UUID) string {
	if u == nil {
		return ""
	}
	return u.String()
}
