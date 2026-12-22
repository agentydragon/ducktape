package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/protobuf/proto"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// EndSandbox settles delivery for an exact Sandbox UID. Retained Sessions own
// their original commands and receipts. The UID fence prevents further delivery.
func (s *Store) EndSandbox(ctx context.Context, sandboxUID string) error {
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "sandbox:"+sandboxUID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO deleted_sandbox (sandbox_uid) VALUES ($1) ON CONFLICT DO NOTHING", sandboxUID); err != nil {
			return err
		}
		// Lock every Session lease before touching delivery rows. Inserting an
		// expired placeholder also serializes acquisition of a missing lease row. The
		// exclusive Sandbox advisory lock above prevents new admission and worker
		// writes until cleanup commits.
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_delivery_lease (session_id,holder,expires_at)
			SELECT session_id,$2,'-infinity'::timestamptz FROM session WHERE sandbox_uid=$1
			ORDER BY session_id ON CONFLICT (session_id) DO UPDATE SET session_id=EXCLUDED.session_id`, sandboxUID, uuid.Nil); err != nil {
			return err
		}
		// Only previously materialized native Sessions have an owner to resume.
		// Decode the immutable spec rather than guessing from the presence of a
		// continuation: the watch can lag the materialization receipt.
		rows, err := tx.QueryContext(ctx, "SELECT "+sessionColumns+" FROM session WHERE sandbox_uid=$1 AND environment_deleted_at IS NULL AND state_value=$2 AND closed_at IS NULL ORDER BY session_id FOR UPDATE", sandboxUID, SessionAcceptedState)
		if err != nil {
			return err
		}
		defer rows.Close()
		var retained []string
		for rows.Next() {
			session, err := scanSession(rows)
			if err != nil {
				return err
			}
			if session.Spec.GetPlacement().GetEnvironmentHosted() != nil {
				retained = append(retained, session.SessionID)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session SET environment_deleted_at=now(),
			retain_detached_input=true,updated_at=now() WHERE session_id=ANY($1)`, pq.Array(retained)); err != nil {
			return err
		}
		// The sticky forwarding marker distinguishes an interrupted claim
		// from an input that might already have reached the old Runtime.
		if _, err := tx.ExecContext(ctx, `WITH held AS (UPDATE dispatch SET state_value=$2,reason=NULL,
			wake_from_incarnation=NULL,wake_requested_at=NULL,delivery_blocker=NULL,
			wake_assessment=DEFAULT,updated_at=now()
			WHERE sandbox_uid=$1 AND state_value IN ($2,$3) AND NOT delivery_attempted
			AND operation_value=$4 AND session_id=ANY($5) RETURNING session_id)
			SELECT pg_notify($6, session_id) FROM (SELECT DISTINCT session_id FROM held) s`,
			sandboxUID, QueueState, DeliveringState, commandpb.Operation_OPERATION_SUBMIT_INPUT, pq.Array(retained), NotifyChannel); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `WITH settled AS (UPDATE dispatch SET
			state_value=CASE WHEN delivery_attempted OR state_value=$4 THEN $5::integer ELSE $6::integer END,
			reason='sandbox_deleted',updated_at=now()
			WHERE sandbox_uid=$1 AND (state_value IN ($2,$3) OR (state_value=$4 AND operation_value=$8))
			AND NOT (state_value=$2 AND operation_value=$8 AND NOT delivery_attempted
				AND EXISTS (SELECT FROM session s WHERE s.session_id=dispatch.session_id AND s.retain_detached_input))
			RETURNING session_id)
			SELECT pg_notify($7, session_id) FROM (SELECT DISTINCT session_id FROM settled) s`,
			sandboxUID, QueueState, DeliveringState, AdmittedState, UnknownState, FailedState, NotifyChannel, commandpb.Operation_OPERATION_SUBMIT_INPUT); err != nil {
			return err
		}
		// Older schemas allowed standalone dispatches. Preserve their existing cleanup.
		if _, err := tx.ExecContext(ctx, `DELETE FROM dispatch d WHERE d.sandbox_uid=$1 AND NOT EXISTS
			(SELECT FROM session s WHERE (s.session_id,s.sandbox_name,s.sandbox_uid) =
				(d.session_id,d.sandbox_name,d.sandbox_uid))`, sandboxUID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session SET
			environment_deleted_at=COALESCE(environment_deleted_at, now()),
			state_value=CASE state_value WHEN $2 THEN $3 WHEN $4 THEN $5 ELSE state_value END,
			reason=CASE WHEN state_value IN ($2,$4) THEN 'sandbox_deleted' ELSE reason END,
			updated_at=CASE WHEN environment_deleted_at IS NULL THEN now() ELSE updated_at END
			WHERE sandbox_uid=$1 AND environment_deleted_at IS NULL`,
			sandboxUID, SessionWaitingState, SessionFailedState, SessionInProgressState, SessionUnknownState); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_delivery_lease WHERE session_id IN
			(SELECT session_id FROM session WHERE sandbox_uid=$1)`, sandboxUID); err != nil {
			return err
		}
		return nil
	})
}

func (s *Store) ListSandboxUIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT sandbox_uid::text FROM dispatch d
		WHERE NOT EXISTS (SELECT FROM deleted_sandbox e WHERE e.sandbox_uid=d.sandbox_uid)
		UNION SELECT sandbox_uid::text FROM session WHERE environment_deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]struct{}{}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		result[uid] = struct{}{}
	}
	return result, rows.Err()
}

var ErrHandoff = errors.New("Session placement or handoff changed")

// Handoff is an immutable reservation of one destination per source generation.
type Handoff struct {
	SessionID          string
	Generation         int64
	PreviousUID        string
	Destination        *sessionpb.ExactEnvironment
	Seal               *sessionpb.Sealed
	HistoryTransferred bool
	Completed          bool
}

func (s *Store) ReadHandoff(ctx context.Context, id string, generation int64) (*Handoff, error) {
	h := &Handoff{SessionID: id, Generation: generation, Destination: &sessionpb.ExactEnvironment{}, Seal: &sessionpb.Sealed{}}
	var data []byte
	err := s.DB.QueryRowContext(ctx, `SELECT previous_uid::text,destination_name,destination_uid::text,
		seal,history_transferred,completed_at IS NOT NULL FROM session_handoff WHERE session_id=$1 AND generation=$2`,
		id, generation).Scan(&h.PreviousUID, &h.Destination.Name, &h.Destination.Uid, &data, &h.HistoryTransferred, &h.Completed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if data == nil {
		h.Seal = nil
	} else if err := proto.Unmarshal(data, h.Seal); err != nil {
		return nil, err
	}
	return h, nil
}

// BeginHandoff commits the chosen target before either remote side effect.
// Conflicting retries must never redirect a possibly committed transfer.
func (s *Store) BeginHandoff(ctx context.Context, h *Handoff, caller Caller) error {
	var data []byte
	if h.Seal != nil {
		var err error
		data, err = Wire(h.Seal)
		if err != nil {
			return err
		}
	}
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := lockLiveSandbox(ctx, tx, h.Destination.Uid, s.SharedEnvironments); err != nil {
			return err
		}
		if err := sessionLock(ctx, tx, h.SessionID); err != nil {
			return err
		}
		query, args := sessionForCaller(h.SessionID, caller)
		row, err := scanSession(tx.QueryRowContext(ctx, query+" FOR UPDATE", args...))
		if err != nil {
			return err
		}
		if row.ClosedAt != nil || !row.RetainDetachedInput || row.SandboxUID != h.PreviousUID ||
			row.PlacementGeneration != h.Generation || row.Continuation.GetNativeSessionId() == "" ||
			row.Continuation.GetHarnessStoreUid() == "" || (h.Seal != nil && h.Seal.GetIncarnationUid() == "") {
			return ErrHandoff
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO session_handoff(session_id,generation,previous_uid,destination_name,destination_uid,seal)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, h.SessionID, h.Generation, h.PreviousUID, h.Destination.Name, h.Destination.Uid, data)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count != 1 {
			return ErrHandoff
		}
		return nil
	})
}

func (s *Store) RecordHistoryTransfer(ctx context.Context, h *Handoff) error {
	result, err := s.DB.ExecContext(ctx, `UPDATE session_handoff SET history_transferred=true WHERE session_id=$1
		AND generation=$2 AND destination_uid=$3`, h.SessionID, h.Generation, h.Destination.Uid)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count != 1 {
		return ErrHandoff
	}
	return nil
}

// CompleteHandoff publishes the restored host and releases its queue together.
// The destination deletion fence and source generation prevent stale retries
// from moving work onto a later placement.
func (s *Store) CompleteHandoff(ctx context.Context, h *Handoff, caller Caller) error {
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := lockLiveSandbox(ctx, tx, h.Destination.Uid, s.SharedEnvironments); err != nil {
			return err
		}
		if err := sessionLock(ctx, tx, h.SessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM session_delivery_lease WHERE session_id=$1", h.SessionID); err != nil {
			return err
		}
		query, args := sessionForCaller(h.SessionID, caller)
		row, err := scanSession(tx.QueryRowContext(ctx, query+" FOR UPDATE", args...))
		if err != nil {
			return err
		}
		if row.ClosedAt != nil || !row.RetainDetachedInput || row.SandboxUID != h.PreviousUID || row.PlacementGeneration != h.Generation {
			return ErrHandoff
		}
		result, err := tx.ExecContext(ctx, `UPDATE session_handoff SET completed_at=now() WHERE session_id=$1
			AND generation=$2 AND previous_uid=$3 AND destination_name=$4 AND destination_uid=$5
			AND (seal IS NULL OR history_transferred) AND completed_at IS NULL`, h.SessionID, h.Generation, h.PreviousUID, h.Destination.Name, h.Destination.Uid)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count != 1 {
			return ErrHandoff
		}
		spec := proto.CloneOf(row.Spec)
		host := sessionplacement.Target(spec.GetPlacement())
		host.Name, host.Uid = h.Destination.Name, h.Destination.Uid
		data, err := Wire(spec)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session_placement SET generation=generation+1,
			environment_name=$2,environment_uid=$3 WHERE session_id=$1`, h.SessionID, host.Name, host.Uid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session SET creation_spec=COALESCE(creation_spec,spec),spec=$4,
			sandbox_name=$2,sandbox_uid=$3,environment_deleted_at=NULL,retain_detached_input=false,
			activity=NULL,activity_epoch=NULL,wake_from_incarnation=NULL,wake_requested_at=NULL,
			delivery_blocker=NULL,wake_assessment=DEFAULT,updated_at=now() WHERE session_id=$1`, h.SessionID, host.Name, host.Uid, data); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE dispatch SET
			receipt_name=CASE WHEN state_value<>$4 THEN COALESCE(receipt_name,sandbox_name) END,
			receipt_uid=CASE WHEN state_value<>$4 THEN COALESCE(receipt_uid,sandbox_uid) END,
			sandbox_name=$2,sandbox_uid=$3 WHERE session_id=$1 AND sandbox_uid=$5`, h.SessionID, host.Name, host.Uid, QueueState, h.PreviousUID); err != nil {
			return err
		}
		if err := notify(ctx, tx, h.SessionID); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, h.SessionID)
	})
}
