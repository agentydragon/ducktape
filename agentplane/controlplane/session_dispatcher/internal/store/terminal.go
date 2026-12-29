package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/protobuf/proto"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/google/uuid"
)

// EndEnvironment settles delivery for an exact Environment UID. Retained Sessions own
// their original commands and receipts. The UID fence prevents further delivery.
func (s *Store) EndEnvironment(ctx context.Context, environmentUID string) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := q.AdvisoryXactLock(ctx, "sandbox:"+environmentUID); err != nil {
			return err
		}
		if err := q.InsertDeletedEnvironment(ctx, environmentUID); err != nil {
			return err
		}
		// Lock every Session lease before touching delivery rows. The exclusive Environment advisory
		// lock above prevents new admission and worker writes until cleanup commits.
		if err := q.LockEnvironmentSessionLeases(ctx, uuid.Nil.String(), environmentUID); err != nil {
			return err
		}
		// Only previously materialized native Sessions have an owner to resume.
		// Decode the immutable spec rather than guessing from the presence of a
		// continuation: the watch can lag the materialization receipt.
		rows, err := q.EnvironmentAcceptedSessionsForUpdate(ctx, environmentUID, int32(SessionAcceptedState))
		if err != nil {
			return err
		}
		sessions, err := sessionsFrom(rows)
		if err != nil {
			return err
		}
		var retained []string
		for _, session := range sessions {
			if session.Spec.GetPlacement().GetEnvironmentHosted() != nil {
				retained = append(retained, session.SessionID)
			}
		}
		if err := q.RetainDetachedInput(ctx, retained); err != nil {
			return err
		}
		if err := q.HoldRetainedInput(ctx, sqlcdb.HoldRetainedInputParams{
			QueuedState: int32(QueueState), SandboxUID: environmentUID, DeliveringState: int32(DeliveringState),
			SubmitInput: int32(commandpb.Operation_OPERATION_SUBMIT_INPUT), SessionIds: retained, Channel: NotifyChannel,
		}); err != nil {
			return err
		}
		if err := q.SettleDeletedEnvironmentDispatches(ctx, sqlcdb.SettleDeletedEnvironmentDispatchesParams{
			AdmittedState: int32(AdmittedState), UnknownState: int32(UnknownState), FailedState: int32(FailedState),
			SandboxUID: environmentUID, QueuedState: int32(QueueState), DeliveringState: int32(DeliveringState),
			SubmitInput: int32(commandpb.Operation_OPERATION_SUBMIT_INPUT), Channel: NotifyChannel,
		}); err != nil {
			return err
		}
		if err := q.EndEnvironmentSessions(ctx, sqlcdb.EndEnvironmentSessionsParams{
			WaitingState: int32(SessionWaitingState), FailedState: int32(SessionFailedState),
			InProgressState: int32(SessionInProgressState), UnknownState: int32(SessionUnknownState), SandboxUID: environmentUID,
		}); err != nil {
			return err
		}
		return q.DeleteEnvironmentSessionLeases(ctx, environmentUID)
	})
}

func (s *Store) ListEnvironmentUIDs(ctx context.Context) (map[string]struct{}, error) {
	uids, err := s.q.ListEnvironmentUIDs(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		result[uid] = struct{}{}
	}
	return result, nil
}

var ErrHandoff = errors.New("Session placement or handoff changed")

// Handoff is an immutable reservation of one destination per source generation.
type Handoff struct {
	SessionID          string
	Generation         int64
	PreviousUID        string
	DestinationName    string
	DestinationUID     string
	Seal               *sessionpb.Sealed
	HistoryTransferred bool
	Completed          bool
}

func (s *Store) ReadHandoff(ctx context.Context, id string, generation int64) (*Handoff, error) {
	row, err := s.q.ReadHandoff(ctx, id, generation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	h := &Handoff{
		SessionID: id, Generation: generation, PreviousUID: row.PreviousUID,
		DestinationName: row.DestinationName, DestinationUID: row.DestinationUID,
		HistoryTransferred: row.HistoryTransferred, Completed: row.Completed,
	}
	if row.Seal != nil {
		h.Seal = &sessionpb.Sealed{}
		if err := proto.Unmarshal(row.Seal, h.Seal); err != nil {
			return nil, err
		}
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
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := s.lockLiveEnvironment(ctx, q, h.DestinationUID); err != nil {
			return err
		}
		if err := sessionLock(ctx, q, h.SessionID); err != nil {
			return err
		}
		row, err := lockSessionForCaller(ctx, q, h.SessionID, caller)
		if err != nil {
			return err
		}
		if row.ClosedAt != nil || !row.RetainDetachedInput || row.EnvironmentUID != h.PreviousUID ||
			row.PlacementGeneration != h.Generation || row.Continuation.GetNativeSessionId() == "" ||
			row.Continuation.GetHarnessStoreUid() == "" || (h.Seal != nil && h.Seal.GetIncarnationUid() == "") {
			return ErrHandoff
		}
		count, err := q.InsertHandoff(ctx, sqlcdb.InsertHandoffParams{
			SessionID: h.SessionID, Generation: h.Generation, PreviousUID: h.PreviousUID,
			DestinationName: h.DestinationName, DestinationUID: h.DestinationUID, Seal: data,
		})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrHandoff
		}
		return nil
	})
}

func (s *Store) RecordHistoryTransfer(ctx context.Context, h *Handoff) error {
	count, err := s.q.RecordHistoryTransfer(ctx, h.SessionID, h.Generation, h.DestinationUID)
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrHandoff
	}
	return nil
}

// CompleteHandoff publishes the restored host and releases its queue together.
// The destination deletion fence and source generation prevent stale retries
// from moving work onto a later placement.
func (s *Store) CompleteHandoff(ctx context.Context, h *Handoff, caller Caller) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := s.lockLiveEnvironment(ctx, q, h.DestinationUID); err != nil {
			return err
		}
		if err := sessionLock(ctx, q, h.SessionID); err != nil {
			return err
		}
		if err := q.DeleteSessionLease(ctx, h.SessionID); err != nil {
			return err
		}
		row, err := lockSessionForCaller(ctx, q, h.SessionID, caller)
		if err != nil {
			return err
		}
		if row.ClosedAt != nil || !row.RetainDetachedInput || row.EnvironmentUID != h.PreviousUID || row.PlacementGeneration != h.Generation {
			return ErrHandoff
		}
		count, err := q.CompleteHandoff(ctx, sqlcdb.CompleteHandoffParams{
			SessionID: h.SessionID, Generation: h.Generation, PreviousUID: h.PreviousUID,
			DestinationName: h.DestinationName, DestinationUID: h.DestinationUID,
		})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrHandoff
		}
		spec := proto.CloneOf(row.Spec)
		if spec.GetPlacement().GetEnvironmentHosted() == nil || !sessionplacement.SetTargetUID(spec.GetPlacement(), h.DestinationUID) {
			return ErrHandoff
		}
		data, err := Wire(spec)
		if err != nil {
			return err
		}
		if err := q.MoveSessionPlacement(ctx, h.DestinationName, h.DestinationUID, h.SessionID); err != nil {
			return err
		}
		if err := q.MoveSession(ctx, sqlcdb.MoveSessionParams{
			Spec: data, SandboxName: h.DestinationName, SandboxUID: h.DestinationUID, SessionID: h.SessionID,
		}); err != nil {
			return err
		}
		if err := q.MoveDispatches(ctx, sqlcdb.MoveDispatchesParams{
			QueuedState: int32(QueueState), SandboxName: h.DestinationName, SandboxUID: h.DestinationUID, SessionID: h.SessionID,
			PreviousUID: h.PreviousUID,
		}); err != nil {
			return err
		}
		if err := notify(ctx, tx, h.SessionID); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, h.SessionID)
	})
}
