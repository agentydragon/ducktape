package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/environmentcontext"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/protobuf/proto"
)

// executorBinding requires the conversation owner lock. A missing targeted
// binding has no fence until the first authenticated Open.
func executorBinding(ctx context.Context, tx *sql.Tx, owner Owner, fixed *string) (sqlcdb.SamplerExecutorBinding, error) {
	if owner.executorEnvironment == nil {
		return sqlcdb.SamplerExecutorBinding{ExecutorSession: fixed}, nil
	}
	row, err := sqlcdb.New(tx).ExecutorBinding(ctx, owner.ConversationID, *owner.executorEnvironment)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcdb.SamplerExecutorBinding{}, nil
	}
	return row, err
}

func lockExecutorBinding(ctx context.Context, tx *sql.Tx, owner Owner) (sqlcdb.SamplerExecutorBinding, error) {
	var retained sql.NullString
	if err := lockOwnerField(ctx, tx, owner, "executor_session", &retained); err != nil {
		return sqlcdb.SamplerExecutorBinding{}, err
	}
	return executorBinding(ctx, tx, owner, optionalString(retained))
}

func saveExecutorBinding(ctx context.Context, tx *sql.Tx, owner Owner, incarnation string, id, shell *string) error {
	q := sqlcdb.New(tx)
	if owner.executorEnvironment == nil {
		return q.SetExecutorSession(ctx, id, shell, owner.ConversationID)
	}
	if incarnation == "" {
		return protocol.ErrPrecondition
	}
	return q.SaveExecutorBinding(ctx, sqlcdb.SaveExecutorBindingParams{
		ConversationID: owner.ConversationID, EnvironmentUID: *owner.executorEnvironment,
		IncarnationUID: incarnation, ExecutorSession: id, ExecutorShell: shell,
	})
}

// ExecutorIncarnation reads the last verified fence even after the native session was lost.
// Fixed Sessions retain the fence in their Session configuration.
func (s *Store) ExecutorIncarnation(ctx context.Context, owner Owner) (string, error) {
	if owner.executorEnvironment == nil {
		return "", protocol.ErrInvalid
	}
	var incarnation string
	err := s.transaction(ctx, "sampler.executor_incarnation", func(ctx context.Context, tx *sql.Tx) error {
		b, err := lockExecutorBinding(ctx, tx, owner)
		if err != nil {
			return err
		}
		incarnation = b.IncarnationUID
		return nil
	})
	return incarnation, err
}

// ExecutorSession returns the retained executor session under the current owner's lease fence.
func (s *Store) ExecutorSession(ctx context.Context, owner Owner) (string, bool, error) {
	var retained sql.NullString
	err := s.transaction(ctx, "sampler.executor_session", func(ctx context.Context, tx *sql.Tx) error {
		b, err := lockExecutorBinding(ctx, tx, owner)
		retained = nullString(b.ExecutorSession)
		return err
	})
	if err != nil {
		return "", false, err
	}
	return retained.String, retained.Valid, nil
}

// ExecutorSessionToResume returns the session pinned by live remote process handles.
// Check both under the same owner lock. Unread output from exited processes is local.
func (s *Store) ExecutorSessionToResume(ctx context.Context, owner Owner) (sessionID string, err error) {
	err = s.transaction(ctx, "sampler.executor_session_to_resume", func(ctx context.Context, tx *sql.Tx) error {
		binding, err := lockExecutorBinding(ctx, tx, owner)
		if err != nil {
			return err
		}
		retained := nullString(binding.ExecutorSession)
		live, err := sqlcdb.New(tx).ExecutorHasLiveProcess(ctx, owner.ConversationID, owner.executorEnvironment)
		if err != nil || !live {
			return err
		}
		if !retained.Valid {
			return &protocol.UnknownEffectError{Reason: "live execution handles have no retained execution session; session substitution is unsafe"}
		}
		sessionID = retained.String
		// The new lease fences writes by the previous sampler. Adopt only
		// handles pinned to this retained native session, without replaying calls.
		if owner.executorEnvironment != nil {
			return sqlcdb.New(tx).AdoptExecutorProcesses(ctx, int32(owner.Generation), owner.ConversationID, *owner.executorEnvironment)
		}
		return nil
	})
	return sessionID, err
}

// BindInitialExecutorSession atomically stores the verified first-open incarnation and native
// session. Older configuration rows already carry an incarnation and continue using that fence.
func (s *Store) BindInitialExecutorSession(ctx context.Context, owner Owner, environmentUID, incarnationUID, sessionID string, shell *string) error {
	if environmentUID == "" || incarnationUID == "" || sessionID == "" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.bind_initial_executor_session", func(ctx context.Context, tx *sql.Tx) error {
		binding, err := lockExecutorBinding(ctx, tx, owner)
		if err != nil {
			return err
		}
		retained := nullString(binding.ExecutorSession)
		session, err := sessionForConversation(ctx, tx, owner.ConversationID)
		if err != nil {
			return err
		}
		if owner.executorEnvironment != nil {
			if *owner.executorEnvironment != environmentUID || binding.IncarnationUID != "" && binding.IncarnationUID != incarnationUID || retained.Valid && retained.String != sessionID {
				return protocol.ErrPrecondition
			}
			if err := saveExecutorBinding(ctx, tx, owner, incarnationUID, &sessionID, shell); err != nil {
				return err
			}
			return s.appendProgress(ctx, tx, session, &eventpb.ExecutionProgress{
				OperationId: sessionID, Kind: eventpb.ExecutionProgress_KIND_EXECUTOR, Phase: eventpb.ExecutionProgress_PHASE_OPENED,
			})
		}
		configuration := new(sessionconfig.Configuration)
		if err := proto.Unmarshal(session.Configuration, configuration); err != nil {
			return err
		}
		if configuration.GetExecutor().GetTarget().GetUid() != environmentUID ||
			configuration.GetExpectedIncarnationUid() != "" && configuration.GetExpectedIncarnationUid() != incarnationUID ||
			retained.Valid && retained.String != sessionID {
			return protocol.ErrPrecondition
		}
		configuration.ExpectedIncarnationUid = incarnationUID
		wire, err := proto.Marshal(configuration)
		if err != nil {
			return err
		}
		if err := sqlcdb.New(tx).SetSessionConfiguration(ctx, wire, session.ID); err != nil {
			return err
		}
		session.Configuration = wire
		if err := sqlcdb.New(tx).SetExecutorSession(ctx, &sessionID, shell, owner.ConversationID); err != nil {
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
		binding, err := lockExecutorBinding(ctx, tx, owner)
		if err != nil {
			return err
		}
		retained := nullString(binding.ExecutorSession)
		if retained.Valid && retained.String != sessionID {
			liveProcess, err := sqlcdb.New(tx).ExecutorHasLiveProcess(ctx, owner.ConversationID, owner.executorEnvironment)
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
		return saveExecutorBinding(ctx, tx, owner, binding.IncarnationUID, &sessionID, shell)
	})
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
		if sourceID == "" {
			var err error
			sourceID, err = putRecordObject(objects, EnvironmentUpdateObject{
				SessionID: session.ID, Before: environmentRecordOf(conversation.EnvironmentContext), After: *environmentRecordOf(current),
			})
			if err != nil {
				return err
			}
		}
		origin := protocol.RecordOrigin{Kind: protocol.RecordOriginEnvironment, ObjectID: sourceID}
		if previous != nil {
			origin.Projection = protocol.RecordProjectionEnvironmentDiff
		}
		return state.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: update}}, afterCompaction, origin)
	}); err != nil {
		return err
	}
	conversation.EnvironmentContext = current
	return nil
}

func persistSession(ctx context.Context, tx *sql.Tx, session *Session) error {
	return sqlcdb.New(tx).UpdateSession(ctx, sqlcdb.UpdateSessionParams{
		Model: session.Model, Effort: session.Effort, ActiveTurn: session.ActiveTurn, ActiveCommand: session.ActiveCommand,
		WorkspacePrepared: session.WorkspacePrepared, SetupState: int32(session.SetupState), SetupStarted: session.SetupStarted,
		Blocked: session.Blocked, BlockedReason: session.BlockedReason, Cursor: int32(session.Cursor),
		AwaitingNativeRecoveryTurn: session.awaitingNativeRecoveryTurn, SessionID: session.ID,
	})
}

func (s *Store) PreparedWorkspace(ctx context.Context, owner Owner, sessionID string) error {
	return s.transaction(ctx, "sampler.prepared_workspace", func(ctx context.Context, tx *sql.Tx) error {
		session, err := lockOwnedSession(ctx, tx, owner, sessionID)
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
		session, err := lockOwnedSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		if session.SetupStarted {
			return s.settleSetup(ctx, tx, session, nil)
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
		session, err := lockOwnedSession(ctx, tx, owner, sessionID)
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
		session, err := lockOwnedSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		return s.settleSetup(ctx, tx, session, exitCode)
	})
}

func (s *Store) settleSetup(ctx context.Context, tx *sql.Tx, session *Session, exitCode *int) error {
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
		if err := s.blockQueue(ctx, tx, session, reason); err != nil {
			return err
		}
		if err := setConversationStopped(ctx, tx, session.ConversationID, true); err != nil {
			return err
		}
	}
	return persistSession(ctx, tx, session)
}

func (s *Store) appendProgress(ctx context.Context, tx *sql.Tx, session *Session, progress *eventpb.ExecutionProgress) error {
	_, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_ExecutionProgress{ExecutionProgress: progress}})
	return err
}
