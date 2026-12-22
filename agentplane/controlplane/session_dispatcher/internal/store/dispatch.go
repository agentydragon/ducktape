package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

type Dispatch struct {
	DeliveryAttempted       bool
	Position                int64
	CommandID, SessionID    string
	SandboxName, SandboxUID string
	WakeFromIncarnation     *string
	WakeRequestedAt         *time.Time
	Operation               commandpb.Operation
	Command                 *commandpb.Command
	State                   dispatcherpb.DeliveryState
	Reason                  string
	Admission               *eventlogpb.EventEntry
	DeliveryBlocker         *environmentpb.DeliveryBlocker
	WakeAssessment          *environmentpb.WakeAssessment
	Attribution             Attribution
	Traceparent             string
	CreatedAt, UpdatedAt    time.Time
}

// dispatchColumns and scanDispatch use the same field order. The Dispatch row has SQL alias d.
const dispatchColumns = `d.position, d.command_id, d.session_id, COALESCE(d.receipt_name,d.sandbox_name), COALESCE(d.receipt_uid,d.sandbox_uid)::text,
	d.wake_from_incarnation, d.wake_requested_at, COALESCE(d.operation_value,0), d.command, COALESCE(d.state_value,0),
	d.reason, d.admission, d.traceparent, d.created_at, d.updated_at,
	d.delivery_blocker, d.wake_assessment, d.delivery_attempted,
	d.actor_identity_name, d.actor_identity_uid, d.actor_identity_pod_name, d.actor_identity_pod_uid,
	d.service_spiffe_id, d.delegated_identity_name, d.delegated_identity_uid, d.action_request_id, d.action_execution_id`

func scanDispatch(row interface{ Scan(...any) error }) (*Dispatch, error) {
	d := &Dispatch{}
	var incarnation, reason sql.NullString
	var identityName, identityUID, identityPodName, identityPodUID sql.NullString
	var wakeAt sql.NullTime
	var commandBytes, admissionBytes, blockerBytes, wakeBytes []byte
	var service serviceProof
	err := row.Scan(&d.Position, &d.CommandID, &d.SessionID, &d.SandboxName, &d.SandboxUID,
		&incarnation, &wakeAt, &d.Operation, &commandBytes, &d.State,
		&reason, &admissionBytes, &d.Traceparent, &d.CreatedAt, &d.UpdatedAt,
		&blockerBytes, &wakeBytes, &d.DeliveryAttempted,
		&identityName, &identityUID, &identityPodName, &identityPodUID,
		&service.actor, &service.name, &service.uid, &service.requestID, &service.executionID)
	if err != nil {
		return nil, err
	}
	if incarnation.Valid {
		d.WakeFromIncarnation = &incarnation.String
	}
	if wakeAt.Valid {
		d.WakeRequestedAt = &wakeAt.Time
	}
	if reason.Valid {
		d.Reason = reason.String
	}
	d.Command = &commandpb.Command{}
	if err := proto.Unmarshal(commandBytes, d.Command); err != nil {
		return nil, err
	}
	if admissionBytes != nil {
		d.Admission = &eventlogpb.EventEntry{}
		if err := proto.Unmarshal(admissionBytes, d.Admission); err != nil {
			return nil, err
		}
	}
	d.DeliveryBlocker, err = unmarshalDeliveryBlocker(blockerBytes)
	if err != nil {
		return nil, err
	}
	d.WakeAssessment, err = unmarshalWakeAssessment(wakeBytes)
	if err != nil {
		return nil, err
	}
	d.Attribution, err = scanAttribution(identityName, identityUID, identityPodName, identityPodUID)
	if err != nil {
		return nil, err
	}
	// A legacy row attributed only through retired columns reads as unattributed.
	d.Attribution, err = service.attribution(d.Attribution)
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
func (s *Store) Enqueue(ctx context.Context, sessionID, sandboxName, sandboxUID string, command *commandpb.Command, caller Caller) (*Dispatch, error) {
	if command == nil || command.GetCommandId() == "" || sessionID == "" || sandboxName == "" {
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
	err = transaction(ctx, s.DB, func(tx *sql.Tx) error {
		fence := lockLiveSandbox(ctx, tx, sandboxUID, s.SharedEnvironments)
		if fence != nil && (!errors.Is(fence, ErrSandboxDeleted) || op != commandpb.Operation_OPERATION_SUBMIT_INPUT) {
			return fence
		}
		if err := sessionLock(ctx, tx, sessionID); err != nil {
			return err
		}
		if fence != nil {
			var retained bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM session WHERE session_id=$1 AND sandbox_uid=$2 AND retain_detached_input)", sessionID, sandboxUID).Scan(&retained); err != nil {
				return err
			}
			if !retained {
				return fence
			}
		}
		var err error
		result, err = s.enqueueLocked(ctx, tx, sessionID, sandboxName, sandboxUID, command, op, data, wakeAssessment, caller)
		return err
	})
	return result, err
}

// enqueueLocked stores the command in tx, which already holds the Sandbox deletion fence and Session lock.
func (s *Store) enqueueLocked(ctx context.Context, tx *sql.Tx, sessionID, sandboxName, sandboxUID string, command *commandpb.Command, op commandpb.Operation, data, wakeAssessment []byte, caller Caller) (*Dispatch, error) {
	query, arguments := sessionForCaller(sessionID, caller)
	session, err := scanSession(tx.QueryRowContext(ctx, query+" FOR SHARE", arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if session.SandboxName != sandboxName || session.SandboxUID != sandboxUID {
		return nil, ErrNotAuthorized
	}
	// A command ID is global, even when two senders race through different
	// Session locks.
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "command:"+command.GetCommandId()); err != nil {
		return nil, err
	}
	existing, err := scanDispatch(tx.QueryRowContext(ctx, "SELECT "+dispatchColumns+" FROM dispatch AS d WHERE command_id=$1", command.GetCommandId()))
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
	var count int
	err = tx.QueryRowContext(ctx, "SELECT count(*) FROM dispatch WHERE session_id=$1 AND state_value=$2", sessionID, QueueState).Scan(&count)
	if err == nil && count >= s.QueueCap {
		return nil, fmt.Errorf("%w: session %s holds %d queued commands", ErrQueueFull, sessionID, count)
	}
	if err != nil {
		return nil, err
	}
	arguments = append([]any{
		command.GetCommandId(), sessionID, sandboxName, sandboxUID, op, data, QueueState,
		observability.Traceparent(ctx), wakeAssessment,
	}, attributionValues(callerAttribution(caller))...)
	result, err := scanDispatch(tx.QueryRowContext(ctx, `INSERT INTO dispatch AS d
		(command_id,session_id,sandbox_name,sandbox_uid,operation_value,command,state_value,traceparent,
		 created_at,updated_at,wake_assessment,
		 actor_identity_name,actor_identity_uid,actor_identity_pod_name,actor_identity_pod_uid,
		 service_spiffe_id,delegated_identity_name,delegated_identity_uid,action_request_id,action_execution_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now(),now(),$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING `+dispatchColumns,
		arguments...))
	if err != nil {
		return nil, err
	}
	return result, notify(ctx, tx, sessionID)
}

func (s *Store) GetDispatch(ctx context.Context, id string) (*Dispatch, error) {
	d, err := scanDispatch(s.DB.QueryRowContext(ctx, "SELECT "+dispatchColumns+" FROM dispatch AS d WHERE command_id=$1", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) GetDispatchForCaller(ctx context.Context, id string, caller Caller) (*Dispatch, error) {
	scope, arguments := OwnerScope(caller, "o.", 2)
	query := `SELECT ` + dispatchColumns + ` FROM dispatch AS d
		LEFT JOIN session o ON o.session_id=d.session_id AND o.sandbox_uid=d.sandbox_uid AND o.sandbox_name=d.sandbox_name
		WHERE d.command_id=$1 AND ` + scope
	d, err := scanDispatch(s.DB.QueryRowContext(ctx, query, append([]any{id}, arguments...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// ListDispatchesForCaller returns authorized current receipts in queue order.
func (s *Store) ListDispatchesForCaller(ctx context.Context, filter *dispatcherpb.DispatchFilter, caller Caller) ([]*dispatcherpb.Dispatch, error) {
	column, value := "d.session_id", filter.GetSessionId()
	if filter.GetEnvironmentUid() != "" {
		column, value = "COALESCE(d.receipt_uid,d.sandbox_uid)", filter.GetEnvironmentUid()
	}
	query := `SELECT d.version,d.command_id,d.session_id,COALESCE(d.receipt_name,d.sandbox_name),COALESCE(d.receipt_uid,d.sandbox_uid)::text,COALESCE(d.operation_value,0),COALESCE(d.state_value,0),d.reason,
			d.admission,d.delivery_blocker,d.wake_assessment,d.created_at,d.updated_at,NULL::bytea,false
		FROM dispatch d LEFT JOIN session o ON o.session_id=d.session_id AND o.sandbox_uid=d.sandbox_uid AND o.sandbox_name=d.sandbox_name
		WHERE ` + column + "=$1"
	arguments := []any{value}
	if len(filter.GetCommandIds()) > 0 {
		query += " AND d.command_id = ANY($2)"
		arguments = append(arguments, pq.Array(filter.GetCommandIds()))
	}
	scope, scopeArguments := OwnerScope(caller, "o.", len(arguments)+1)
	rows, err := s.DB.QueryContext(ctx, query+" AND "+scope+" ORDER BY d.position", append(arguments, scopeArguments...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*dispatcherpb.Dispatch
	for rows.Next() {
		change, err := scanDispatchChange(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, change.Dispatch)
	}
	return result, rows.Err()
}

func (s *Store) CancelForCaller(ctx context.Context, id string, caller Caller) (*Dispatch, error) {
	var result *Dispatch
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		scope, arguments := OwnerScope(caller, "o.", 5)
		var err error
		result, err = scanDispatch(tx.QueryRowContext(ctx, `UPDATE dispatch AS d SET state_value=$1, reason='sender', updated_at=now()
			WHERE d.command_id=$2 AND d.state_value=$3 AND NOT d.delivery_attempted AND ($4 OR EXISTS (
				SELECT 1 FROM session o WHERE o.session_id=d.session_id AND o.sandbox_uid=d.sandbox_uid AND o.sandbox_name=d.sandbox_name
				AND `+scope+`))
			RETURNING `+dispatchColumns,
			append([]any{CancelledState, id, QueueState, Privileged(caller)}, arguments...)...))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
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
