package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/protobuf/proto"
)

type Dispatch struct {
	DeliveryAttempted               bool
	Position                        int64
	CommandID, SessionID            string
	EnvironmentName, EnvironmentUID string
	WakeFromIncarnation             *string
	WakeRequestedAt                 *time.Time
	Operation                       commandpb.Operation
	Command                         *commandpb.Command
	State                           dispatcherpb.DeliveryState
	Reason                          string
	Admission                       *eventlogpb.EventEntry
	DeliveryBlocker                 *environmentpb.DeliveryBlocker
	WakeAssessment                  *environmentpb.WakeAssessment
	Attribution                     Attribution
	Traceparent                     string
	CreatedAt, UpdatedAt            time.Time
}

// dispatchFrom converts a stored dispatch row. Its Sandbox address is the receipt's, when it has one.
func dispatchFrom(r sqlcdb.Dispatch) (*Dispatch, error) {
	d := &Dispatch{
		DeliveryAttempted: r.DeliveryAttempted, Position: r.Position, CommandID: r.CommandID, SessionID: r.SessionID,
		EnvironmentName: r.SandboxName, EnvironmentUID: r.SandboxUID,
		WakeFromIncarnation: optionalString(r.WakeFromIncarnation), WakeRequestedAt: optionalTime(r.WakeRequestedAt),
		Operation: commandpb.Operation(r.OperationValue), State: dispatcherpb.DeliveryState(r.StateValue),
		Reason: r.Reason.String, Traceparent: r.Traceparent, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.ReceiptName.Valid {
		d.EnvironmentName = r.ReceiptName.String
	}
	if r.ReceiptUID != nil {
		d.EnvironmentUID = r.ReceiptUID.String()
	}
	d.Command = &commandpb.Command{}
	if err := proto.Unmarshal(r.Command, d.Command); err != nil {
		return nil, err
	}
	if r.Admission != nil {
		d.Admission = &eventlogpb.EventEntry{}
		if err := proto.Unmarshal(r.Admission, d.Admission); err != nil {
			return nil, err
		}
	}
	var err error
	d.DeliveryBlocker, err = unmarshalDeliveryBlocker(r.DeliveryBlocker)
	if err != nil {
		return nil, err
	}
	d.WakeAssessment, err = unmarshalWakeAssessment(r.WakeAssessment)
	if err != nil {
		return nil, err
	}
	d.Attribution, err = scanAttribution(r.ActorIdentityName, r.ActorIdentityUID, r.ActorIdentityPodName, r.ActorIdentityPodUID)
	if err != nil {
		return nil, err
	}
	// A legacy row attributed only through retired columns reads as unattributed.
	d.Attribution, err = serviceProof{
		actor: r.ServiceSpiffeID, name: r.DelegatedIdentityName, uid: r.DelegatedIdentityUID,
		requestID: r.ActionRequestID, executionID: r.ActionExecutionID,
	}.attribution(d.Attribution)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func operation(command *commandpb.Command) (commandpb.Operation, error) {
	switch command.GetOperation().(type) {
	case *commandpb.Command_SubmitInput:
		return commandpb.Operation_OPERATION_SUBMIT_INPUT, nil
	case *commandpb.Command_ChangeModel:
		return commandpb.Operation_OPERATION_CHANGE_MODEL, nil
	case *commandpb.Command_ChangeReasoningEffort:
		return commandpb.Operation_OPERATION_CHANGE_REASONING_EFFORT, nil
	case *commandpb.Command_InterruptTurn:
		return commandpb.Operation_OPERATION_INTERRUPT_TURN, nil
	default:
		return 0, errors.New("not a stored command operation")
	}
}

// Enqueue appends a command for its authenticated caller. It applies the Session's retained owner
// and target binding in the same transaction, including for privileged service callers.
func (s *Store) Enqueue(ctx context.Context, sessionID, environmentName, environmentUID string, command *commandpb.Command, caller Caller) (*Dispatch, error) {
	if command == nil || command.GetCommandId() == "" || sessionID == "" || environmentName == "" {
		return nil, errors.New("command_id, session_id and sandbox are required")
	}
	if err := ValidateCaller(caller); err != nil {
		return nil, err
	}
	op, err := operation(command)
	if err != nil {
		return nil, err
	}
	data, err := Wire(command)
	if err != nil {
		return nil, err
	}
	wakeAssessment, err := Wire(initialWakeAssessment())
	if err != nil {
		return nil, err
	}
	var result *Dispatch
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		fence := s.lockLiveEnvironment(ctx, q, environmentUID)
		if fence != nil && (!errors.Is(fence, ErrEnvironmentDeleted) || op != commandpb.Operation_OPERATION_SUBMIT_INPUT) {
			return fence
		}
		if err := sessionLock(ctx, q, sessionID); err != nil {
			return err
		}
		if fence != nil {
			retained, err := q.RetainsDetachedInput(ctx, sessionID, environmentUID)
			if err != nil {
				return err
			}
			if !retained {
				return fence
			}
		}
		var err error
		result, err = s.enqueueLocked(ctx, tx, q, sessionID, environmentName, environmentUID, command, op, data, wakeAssessment, caller)
		return err
	})
	return result, err
}

// enqueueLocked stores the command in tx, which already holds the Sandbox deletion fence and Session lock.
func (s *Store) enqueueLocked(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, sessionID, environmentName, environmentUID string, command *commandpb.Command, op commandpb.Operation, data, wakeAssessment []byte, caller Caller) (*Dispatch, error) {
	session, err := shareSessionForCaller(ctx, q, sessionID, caller)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if session.EnvironmentName != environmentName || session.EnvironmentUID != environmentUID {
		return nil, ErrNotAuthorized
	}
	// A command ID is global, even when two senders race through different
	// Session locks.
	if err := q.AdvisoryXactLock(ctx, "command:"+command.GetCommandId()); err != nil {
		return nil, err
	}
	existing, err := getDispatch(ctx, q, command.GetCommandId())
	if err == nil {
		oldBytes, err := Wire(existing.Command)
		if err != nil {
			return nil, err
		}
		if existing.SessionID != sessionID || !bytes.Equal(oldBytes, data) {
			return nil, ErrCommandConflict
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if session.ClosedAt != nil {
		return nil, ErrSessionClosed
	}
	if session.State == SessionFailedState || session.State == SessionUnknownState {
		return nil, ErrSessionUnconfirmed
	}
	count, err := q.CountQueuedDispatches(ctx, sessionID, int32(QueueState))
	if err != nil {
		return nil, err
	}
	if count >= int64(s.QueueCap) {
		return nil, fmt.Errorf("%w: session %s holds %d queued commands", ErrQueueFull, sessionID, count)
	}
	attribution, err := attributionColumns(callerAttribution(caller))
	if err != nil {
		return nil, err
	}
	row, err := q.InsertDispatch(ctx, sqlcdb.InsertDispatchParams{
		CommandID: command.GetCommandId(), SessionID: sessionID, SandboxName: environmentName, SandboxUID: environmentUID,
		OperationValue: int32(op), Command: data, StateValue: int32(QueueState),
		Traceparent: observability.Traceparent(ctx), WakeAssessment: wakeAssessment,
		ActorIdentityName: attribution.identityName, ActorIdentityUID: attribution.identityUID,
		ActorIdentityPodName: attribution.podName, ActorIdentityPodUID: attribution.podUID,
		ServiceSpiffeID: attribution.service.actor, DelegatedIdentityName: attribution.service.name,
		DelegatedIdentityUID: attribution.service.uid, ActionRequestID: attribution.service.requestID,
		ActionExecutionID: attribution.service.executionID,
	})
	if err != nil {
		return nil, err
	}
	result, err := dispatchFrom(row)
	if err != nil {
		return nil, err
	}
	return result, notify(ctx, tx, sessionID)
}

func getDispatch(ctx context.Context, q *sqlcdb.Queries, id string) (*Dispatch, error) {
	row, err := q.GetDispatch(ctx, id)
	if err != nil {
		return nil, err
	}
	return dispatchFrom(row)
}

func dispatchesFrom(rows []sqlcdb.Dispatch) ([]*Dispatch, error) {
	var result []*Dispatch
	for _, row := range rows {
		d, err := dispatchFrom(row)
		if err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, nil
}

func (s *Store) GetDispatch(ctx context.Context, id string) (*Dispatch, error) {
	d, err := getDispatch(ctx, s.q, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) GetDispatchForCaller(ctx context.Context, id string, caller Caller) (*Dispatch, error) {
	scope := ScopeOf(caller)
	row, err := s.q.GetDispatchForCaller(ctx, sqlcdb.GetDispatchForCallerParams{
		CommandID: id, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return dispatchFrom(row)
}

// ListDispatchesForCaller returns authorized current receipts in queue order.
func (s *Store) ListDispatchesForCaller(ctx context.Context, filter *dispatcherpb.DispatchFilter, caller Caller) ([]*dispatcherpb.Dispatch, error) {
	scope := ScopeOf(caller)
	var rows []sqlcdb.ListSessionDispatchesRow
	if filter.GetEnvironmentUid() != "" {
		environmentRows, err := s.q.ListEnvironmentDispatches(ctx, sqlcdb.ListEnvironmentDispatchesParams{
			EnvironmentUID: filter.GetEnvironmentUid(), CommandIds: filter.GetCommandIds(),
			Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range environmentRows {
			rows = append(rows, sqlcdb.ListSessionDispatchesRow(row))
		}
	} else {
		var err error
		rows, err = s.q.ListSessionDispatches(ctx, sqlcdb.ListSessionDispatchesParams{
			SessionID: filter.GetSessionId(), CommandIds: filter.GetCommandIds(),
			Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
		})
		if err != nil {
			return nil, err
		}
	}
	var result []*dispatcherpb.Dispatch
	for _, row := range rows {
		change, err := dispatchChangeFrom(row)
		if err != nil {
			return nil, err
		}
		result = append(result, change.Dispatch)
	}
	return result, nil
}

func (s *Store) CancelForCaller(ctx context.Context, id string, caller Caller) (*Dispatch, error) {
	var result *Dispatch
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		scope := ScopeOf(caller)
		row, err := q.CancelDispatchForCaller(ctx, sqlcdb.CancelDispatchForCallerParams{
			CancelledState: int32(CancelledState), CommandID: id, QueuedState: int32(QueueState),
			Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if result, err = dispatchFrom(row); err != nil {
			return err
		}
		return notify(ctx, tx, result.SessionID)
	})
	if err != nil {
		return nil, err
	}
	if result != nil {
		return result, nil
	}
	if _, err := s.GetDispatchForCaller(ctx, id, caller); err != nil {
		return nil, err
	}
	return nil, ErrNotCancellable
}
