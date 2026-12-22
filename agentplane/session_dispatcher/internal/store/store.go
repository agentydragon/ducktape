// Package store stores accepted Session work before delivery. PostgreSQL is
// both the queue and the record of delivery; notifications are only invalidations.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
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
	WakeLimit              = 10
	WakeWindow             = time.Minute
	WakeDeadline           = 10 * time.Minute
	NotifyChannel          = "agentplane_dispatcher_dispatch"
)

var (
	ErrCommandConflict    = errors.New("command_id was used for other work")
	ErrSessionConflict    = errors.New("session_id was opened with another request")
	ErrQueueFull          = errors.New("session queue is full")
	ErrNotFound           = errors.New("dispatch not found")
	ErrNotCancellable     = errors.New("delivery already began")
	ErrNotAuthorized      = errors.New("caller does not own the Session")
	ErrSandboxDeleted     = errors.New("sandbox was deleted")
	ErrSessionUnconfirmed = errors.New("Session is not confirmed")
	// ErrSessionClosed refuses new commands, mailbox appends and mailbox acknowledgements while the Session is closed.
	ErrSessionClosed   = errors.New("Session admission is closed")
	ErrSessionArchived = errors.New("Session is archived")
)

type Store struct {
	DB                 *sql.DB
	QueueCap           int
	SharedEnvironments bool
}

func NewStore(db *sql.DB, queueCap int) *Store { return &Store{DB: db, QueueCap: queueCap} }

func transaction(ctx context.Context, db *sql.DB, f func(*sql.Tx) error) error {
	return postgres.Transaction(ctx, db, sql.TxOptions{}, f)
}

func notify(ctx context.Context, tx *sql.Tx, sessionID string) error {
	return postgres.Notify(ctx, tx, NotifyChannel, sessionID)
}

func sessionLock(ctx context.Context, tx *sql.Tx, sessionID string) error {
	_, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "session:"+sessionID)
	return err
}

// lockLiveSandbox holds admission open until commit. EndSandbox takes the exclusive
// lock before recording a durable tombstone, so stale inventory cannot resurrect work.
// Acquire this before Session, command and ownership locks.
func lockLiveSandbox(ctx context.Context, tx *sql.Tx, sandboxUID string, shared bool) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock_shared(hashtextextended($1, 0))", "sandbox:"+sandboxUID); err != nil {
		return err
	}
	var deleted bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM public.deleted_sandbox WHERE sandbox_uid=$1)", sandboxUID).Scan(&deleted); err != nil {
		return err
	}
	if deleted {
		return ErrSandboxDeleted
	}
	if !shared {
		return nil
	}
	// FOR SHARE also conflicts with non-key updates to the deletion timestamp.
	// Hold the row through admission, never across a Runtime call.
	var expanded bool
	err := tx.QueryRowContext(ctx, `SELECT to_regclass('environment_records.environment_spec') IS NOT NULL
 FROM environment_records.sandbox_record WHERE uid=$1 FOR SHARE`, sandboxUID).Scan(&expanded)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSandboxDeleted
	}
	if err != nil {
		return err
	}
	// At READ COMMITTED this statement sees the result of any write we
	// waited for above. A join in the locking query could read old fields.
	if expanded {
		var deleting bool
		err = tx.QueryRowContext(ctx, `SELECT delete_requested_at IS NOT NULL
 FROM environment_records.environment_spec WHERE environment_uid=$1`, sandboxUID).Scan(&deleting)
		if err == nil {
			if deleting {
				return ErrSandboxDeleted
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	// Old schemas and old writers only have the parent object.
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT object FROM environment_records.sandbox_record WHERE uid=$1`, sandboxUID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSandboxDeleted
	}
	if err != nil {
		return err
	}
	// PostgreSQL JSON extraction can reject escapes in unrelated fields.
	var target struct {
		Metadata struct {
			DeletionTimestamp *string `json:"deletionTimestamp"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &target); err != nil {
		return err
	}
	if target.Metadata.DeletionTimestamp != nil {
		return ErrSandboxDeleted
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

func unmarshalDeliveryBlocker(data []byte) (*environmentpb.DeliveryBlocker, error) {
	if len(data) == 0 {
		return nil, nil
	}
	result := &environmentpb.DeliveryBlocker{}
	if err := proto.Unmarshal(data, result); err != nil {
		return nil, fmt.Errorf("decode delivery blocker: %w", err)
	}
	return result, nil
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

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
