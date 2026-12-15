package sessionstore

import (
	"context"
	"database/sql"
	"fmt"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/environmentcontext"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/protobuf/proto"
)

// ExecutorSession returns the retained executor session under the current owner's lease fence.
func (s *Store) ExecutorSession(ctx context.Context, owner Owner) (string, bool, error) {
	var retained sql.NullString
	err := s.transaction(ctx, "sampler.executor_session", func(ctx context.Context, tx *sql.Tx) error {
		return lockOwnerField(ctx, tx, owner, "executor_session", &retained)
	})
	if err != nil {
		return "", false, err
	}
	return retained.String, retained.Valid, nil
}

// ExecutorSessionToResume returns the session pinned by live remote process handles.
// Check both under the same owner lock. Unread output from exited processes is local.
func (s *Store) ExecutorSessionToResume(ctx context.Context, owner Owner) (string, error) {
	var sessionID string
	err := s.transaction(ctx, "sampler.executor_session_to_resume", func(ctx context.Context, tx *sql.Tx) error {
		var retained sql.NullString
		if err := lockOwnerField(ctx, tx, owner, "executor_session", &retained); err != nil {
			return err
		}
		live, err := hasLiveProcess(ctx, tx, owner.ConversationID)
		if err != nil || !live {
			return err
		}
		if !retained.Valid {
			return &protocol.UnknownEffectError{Reason: "live execution handles have no retained execution session; session substitution is unsafe"}
		}
		sessionID = retained.String
		return nil
	})
	return sessionID, err
}

// BindInitialExecutorSession atomically stores the verified first-open incarnation and native
// session. Older configuration rows already carry an incarnation and continue using that fence.
func (s *Store) BindInitialExecutorSession(ctx context.Context, owner Owner, sandboxUID, incarnationUID, sessionID string, shell *string) error {
	if sandboxUID == "" || incarnationUID == "" || sessionID == "" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.bind_initial_executor_session", func(ctx context.Context, tx *sql.Tx) error {
		var retained sql.NullString
		if err := lockOwnerField(ctx, tx, owner, "executor_session", &retained); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, owner.ConversationID)
		if err != nil {
			return err
		}
		configuration := new(sessionconfig.Configuration)
		if err := proto.Unmarshal(session.Configuration, configuration); err != nil {
			return err
		}
		if configuration.GetExecutor().GetTarget().GetUid() != sandboxUID ||
			configuration.GetExpectedIncarnationUid() != "" && configuration.GetExpectedIncarnationUid() != incarnationUID ||
			retained.Valid && retained.String != sessionID {
			return protocol.ErrPrecondition
		}
		configuration.ExpectedIncarnationUid = incarnationUID
		wire, err := proto.Marshal(configuration)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_session SET configuration=$2 WHERE id=$1`, session.ID, wire); err != nil {
			return err
		}
		session.Configuration = wire
		if err := persistExecutorSession(ctx, tx, owner.ConversationID, sessionID, shell); err != nil {
			return err
		}
		// Advance History's metadata snapshot together with the new incarnation fence.
		return s.appendProgress(ctx, tx, session, &eventpb.ExecutionProgress{
			OperationId: sessionID, Kind: eventpb.ExecutionProgress_KIND_EXECUTOR, Phase: eventpb.ExecutionProgress_PHASE_OPENED,
		})
	})
}

// SetExecutorSession records the exec-server session and the shell it reported, if any.
func (s *Store) SetExecutorSession(ctx context.Context, owner Owner, sessionID string, shell *string) error {
	return s.transaction(ctx, "sampler.set_executor_session", func(ctx context.Context, tx *sql.Tx) error {
		var retained sql.NullString
		if err := lockOwnerField(ctx, tx, owner, "executor_session", &retained); err != nil {
			return err
		}
		if retained.Valid && retained.String != sessionID {
			liveProcess, err := hasLiveProcess(ctx, tx, owner.ConversationID)
			if err != nil {
				return err
			}
			// A JS cell can make its first executor call after setup detached. Only
			// remote process handles pin the retained executor session; the cell's
			// independent host lifetime does not establish any executor dependency.
			if liveProcess {
				return &protocol.UnknownEffectError{Reason: "executor returned another session; existing handles cannot be replaced"}
			}
		}
		return persistExecutorSession(ctx, tx, owner.ConversationID, sessionID, shell)
	})
}

func persistExecutorSession(ctx context.Context, tx *sql.Tx, conversationID, sessionID string, shell *string) error {
	_, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET executor_session=$2,executor_shell=$3 WHERE id=$1`,
		conversationID, sessionID, nullableString(shell))
	return err
}

// recordEnvironmentContext advances the environment baseline. A replacement
// receives the full current environment while the transcript receives any diff.
func (s *Store) recordEnvironmentContext(objects content.ContentWriter, conversation *Conversation, session *Session, refreshCompacted bool) error {
	request := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(session.Configuration, request); err != nil {
		return err
	}
	current := environmentcontext.Current(request.GetSpec().GetCwd(), conversation.ExecutorShell, s.now())
	var sourceID string
	if err := conversation.apply(func(state protocol.Context) error {
		afterCompaction := refreshCompacted && state == conversation.ActiveContext
		previous := conversation.EnvironmentContext
		if afterCompaction {
			previous = nil
		}
		update := environmentcontext.Update(previous, current)
		if update == "" {
			return nil
		}
		if s.contextSourceWrites && sourceID == "" {
			var err error
			sourceID, err = putRecordObject(objects, EnvironmentUpdateObject{
				SessionID: session.ID, Before: conversation.EnvironmentContext, After: current,
			})
			if err != nil {
				return err
			}
		}
		var origin protocol.RecordOrigin
		if sourceID != "" {
			origin = protocol.RecordOrigin{Kind: protocol.RecordOriginEnvironment, ObjectID: sourceID}
			if previous != nil {
				origin.Projection = protocol.RecordProjectionEnvironmentDiff
			}
		}
		return state.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: update}}, afterCompaction, origin)
	}); err != nil {
		return err
	}
	conversation.EnvironmentContext = &current
	return nil
}

func persistSession(ctx context.Context, tx *sql.Tx, session *Session) error {
	_, err := tx.ExecContext(ctx, `UPDATE sampler_session SET model=$2,effort=$3,active_turn=$4,active_command=$5,
		workspace_prepared=$6,setup_state=$7,setup_started=$8,blocked=$9,blocked_reason=$10,cursor=$11,awaiting_native_recovery_turn=$12 WHERE id=$1`,
		session.ID, session.Model, session.Effort, nullableString(session.ActiveTurn), nullableString(session.ActiveCommand),
		session.WorkspacePrepared, int32(session.SetupState), session.SetupStarted, session.Blocked, nullableString(session.BlockedReason), session.Cursor, session.awaitingNativeRecoveryTurn)
	return err
}

func (s *Store) PreparedWorkspace(ctx context.Context, owner Owner, sessionID string) error {
	return s.transaction(ctx, "sampler.prepared_workspace", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwner(ctx, tx, owner); err != nil {
			return err
		}
		_, session, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		session.WorkspacePrepared = true
		if err := s.appendProgress(ctx, tx, session, &eventpb.ExecutionProgress{OperationId: sessionID, Kind: eventpb.ExecutionProgress_KIND_WORKSPACE, Phase: eventpb.ExecutionProgress_PHASE_PREPARED}); err != nil {
			return err
		}
		return persistSession(ctx, tx, session)
	})
}

func (s *Store) StartSetup(ctx context.Context, owner Owner, sessionID string) (bool, error) {
	started := false
	err := s.transaction(ctx, "sampler.start_setup", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		_, session, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if session.SetupStarted {
			return s.settleSetup(ctx, tx, conversation, session, nil)
		}
		session.SetupStarted = true
		if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_SetupStarted{SetupStarted: &eventpb.SetupStarted{}}}); err != nil {
			return err
		}
		started = true
		return persistSession(ctx, tx, session)
	})
	return started, err
}

func (s *Store) SetupOutput(ctx context.Context, owner Owner, sessionID, stream string, data []byte) error {
	if stream != "stdout" && stream != "stderr" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.setup_output", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwner(ctx, tx, owner); err != nil {
			return err
		}
		_, session, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		output := &eventpb.SetupOutput{}
		if stream == "stdout" {
			output.Stream = &eventpb.SetupOutput_Stdout{Stdout: append([]byte(nil), data...)}
		} else {
			output.Stream = &eventpb.SetupOutput_Stderr{Stderr: append([]byte(nil), data...)}
		}
		_, err = s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_SetupOutput{SetupOutput: output}})
		if err != nil {
			return err
		}
		return persistSession(ctx, tx, session)
	})
}

func (s *Store) FinishSetup(ctx context.Context, owner Owner, sessionID string, exitCode *int) error {
	return s.transaction(ctx, "sampler.finish_setup", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		_, session, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		return s.settleSetup(ctx, tx, conversation, session, exitCode)
	})
}

func (s *Store) settleSetup(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, exitCode *int) error {
	if session.SetupState != sessionpb.SetupState_SETUP_STATE_RUNNING {
		return protocol.ErrPrecondition
	}
	session.Blocked = false
	session.BlockedReason = nil
	if exitCode == nil {
		session.SetupState = sessionpb.SetupState_SETUP_STATE_INTERRUPTED
		if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_SetupInterrupted{SetupInterrupted: &eventpb.SetupInterrupted{}}}); err != nil {
			return err
		}
	} else {
		if *exitCode == 0 {
			session.SetupState = sessionpb.SetupState_SETUP_STATE_SUCCEEDED
		} else {
			session.SetupState = sessionpb.SetupState_SETUP_STATE_FAILED
		}
		if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_SetupFinished{
			SetupFinished: &eventpb.SetupFinished{ExitCode: int32(*exitCode)},
		}}); err != nil {
			return err
		}
	}
	if exitCode != nil && *exitCode == 0 {
		if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}); err != nil {
			return err
		}
	} else {
		session.Blocked = true
		var reason string
		if exitCode == nil {
			reason = "setup was interrupted; inspect retained setup output and executor state before opening a new Session because setup attempts are never replayed"
		} else {
			reason = fmt.Sprintf("setup exited with status %d; inspect retained setup output, correct the setup, and open a new Session because setup attempts are never replayed", *exitCode)
		}
		session.BlockedReason = &reason
		conversation.Stopped = true
		if err := s.blockQueue(ctx, tx, session, reason); err != nil {
			return err
		}
		if err := s.updateConversation(ctx, tx, conversation); err != nil {
			return err
		}
	}
	return persistSession(ctx, tx, session)
}

func (s *Store) appendProgress(ctx context.Context, tx *sql.Tx, session *Session, progress *eventpb.ExecutionProgress) error {
	_, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_ExecutionProgress{ExecutionProgress: progress}})
	return err
}
