package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	sessioninstructions "github.com/agentydragon/ducktape/agentplane/session_instructions"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// ResolveRetryNames recovers routing names from an admission owned by this
// caller. CreateSession still compares the complete admission, including both
// requested UIDs. A UID-only executor needs no routing name.
func (s *Store) ResolveRetryNames(ctx context.Context, request *harnesshostpb.CreateSessionRequest, ownerKey string) (*harnesshostpb.CreateSessionRequest, error) {
	placement := request.GetSpec().GetPlacement()
	target := placement.GetCentralSamplerV1().GetExecutorEnvironment()
	identity := request.GetExecutionIdentity()
	if placement.GetCentralSamplerV1() == nil || sessionplacement.TargetUID(placement) == "" || identity.GetUid() == "" ||
		((target == nil || target.Name != "") && identity.Name != "") {
		return request, nil
	}
	if ownerKey == "" {
		return nil, ErrForbidden
	}
	existing, err := s.GetSession(ctx, request.GetSessionId(), ownerKey)
	if errors.Is(err, protocol.ErrMissing) {
		return nil, protocol.ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	previous, err := existing.configurationWithIdentity()
	if err != nil {
		return nil, err
	}
	retry := proto.CloneOf(request)
	if target != nil && target.Name == "" {
		retry.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironment.Name = previous.GetExecutor().GetTarget().GetName()
	}
	if identity.Name == "" {
		retry.ExecutionIdentity.Name = previous.GetExecutionIdentity().GetName()
	}
	return retry, nil
}

// sameAdmission compares private copies. A retry across the writer cutover
// may add or omit the old redundant owner pair. Never collapse two different
// legacy scopes, unknown owner data or a malformed pair. Retained bytes and
// History protection pins stay untouched.
func sameAdmission(previous, admission *sessionconfig.Configuration) bool {
	left, right := previous.GetExecutor(), admission.GetExecutor()
	if !sessionplacement.ValidExecutor(left) || !sessionplacement.ValidExecutor(right) {
		return false
	}
	if (left.Owner == nil) != (right.Owner == nil) {
		legacy := left
		if legacy.Owner == nil {
			legacy = right
		}
		if len(legacy.Owner.ProtoReflect().GetUnknown()) != 0 {
			return false
		}
		legacy.Owner = nil
		legacy.Target.Namespace = ""
	}
	// The first admission owns the executor encoding and journal binding.
	// Compare across encodings only when one side uses the new UID field.
	a, b := previous.GetSpec().GetPlacement(), admission.GetSpec().GetPlacement()
	if (sessionplacement.Target(a) == nil) != (sessionplacement.Target(b) == nil) {
		if !matchesExecutor(a, left) || !matchesExecutor(b, right) ||
			!sessionplacement.NormalizeForComparison(a) || !sessionplacement.NormalizeForComparison(b) {
			return false
		}
		if left.Target.Name == "" || right.Target.Name == "" {
			left.Target.Name, right.Target.Name = "", ""
		}
	}
	return proto.Equal(previous, admission)
}

// NewConfiguration derives the durable executor binding from a HarnessHost request.
// Only the first successful Executor OpenSession establishes the incarnation fence.
func NewConfiguration(request *harnesshostpb.CreateSessionRequest, namespace string) (*sessionconfig.Configuration, error) {
	placement := request.GetSpec().GetPlacement()
	environment := placement.GetCentralSamplerV1().GetExecutorEnvironment()
	uid := sessionplacement.TargetUID(placement)
	if placement.GetCentralSamplerV1() == nil || uid == "" || (environment != nil && environment.Name == "") {
		return nil, protocol.ErrInvalid
	}
	executor := &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Uid: uid}}
	if environment != nil {
		executor.Target.Namespace, executor.Target.Name = namespace, environment.Name
		executor.Owner = &identitypb.ServiceAccount{Namespace: namespace, Name: environment.Name}
	}
	return &sessionconfig.Configuration{
		SessionId: request.GetSessionId(), Spec: proto.CloneOf(request.GetSpec()),
		SetupScript: request.SetupScript, ExecutionIdentity: request.GetExecutionIdentity(),
		Executor: executor,
	}, nil
}

func matchesExecutor(placement *sessionpb.SessionPlacement, executor *identitypb.SandboxDestination) bool {
	legacy := placement.GetCentralSamplerV1().GetExecutorEnvironment()
	return placement.GetCentralSamplerV1() != nil && sessionplacement.ValidExecutor(executor) &&
		sessionplacement.TargetUID(placement) == executor.GetTarget().GetUid() &&
		(legacy == nil || (legacy.Name != "" && legacy.Name == executor.GetTarget().GetName()))
}

func (s *Store) CreateSession(ctx context.Context, request *sessionconfig.Configuration, ownerKey string, api protocol.APIStyle, platformInstructions *string) (*Session, error) {
	if request == nil || request.GetSessionId() == "" || request.GetSpec() == nil || ownerKey == "" || (platformInstructions != nil && strings.TrimSpace(*platformInstructions) == "") {
		return nil, protocol.ErrInvalid
	}
	if !matchesExecutor(request.GetSpec().GetPlacement(), request.GetExecutor()) {
		return nil, protocol.ErrInvalid
	}
	if identity := request.GetExecutionIdentity(); identity == nil || identity.GetName() == "" || identity.GetUid() == "" {
		return nil, protocol.ErrInvalid
	}
	if _, err := newNativeContext(api); err != nil {
		return nil, err
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(request)
	if err != nil {
		return nil, err
	}
	var opened *Session
	err = s.transaction(ctx, "sampler.create_session", func(ctx context.Context, tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		if err := q.LockSessionCreation(ctx, request.SessionId); err != nil {
			return err
		}
		existing, err := sessionResult(q.GetSession(ctx, request.SessionId))
		if err == nil {
			if existing.OwnerKey != ownerKey {
				return ErrForbidden
			}
			previous := &sessionconfig.Configuration{}
			if err := proto.Unmarshal(existing.Configuration, previous); err != nil {
				return err
			}
			// The incarnation is a mutable Executor binding, not immutable admission data.
			// Creation retries remain identical after the first open establishes the fence.
			previous.ExpectedIncarnationUid = ""
			admission := proto.CloneOf(request)
			admission.ExpectedIncarnationUid = ""
			if !sameAdmission(previous, admission) {
				return ErrConflict
			}
			existingAPI, err := q.ConversationAPI(ctx, existing.ConversationID)
			if err != nil {
				return err
			}
			if protocol.APIStyle(existingAPI) != api {
				return protocol.ErrPrecondition
			}
			opened = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		conversationID := uuid.NewString()
		// Freeze the effective prompt at first admission. Session.Configuration below keeps the raw
		// request for idempotency, so a duplicate open never recomposes against changed settings.
		instructions := request.GetSpec().GetInstructions()
		if platformInstructions != nil {
			instructions = sessioninstructions.Compose(*platformInstructions, request.GetSessionId(), instructions)
		}
		if err := q.InsertSessionConversation(ctx, conversationID, instructions, string(api)); err != nil {
			return err
		}
		setupState := sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED
		if request.GetSetupScript() != "" {
			setupState = sessionpb.SetupState_SETUP_STATE_RUNNING
		}
		opened = &Session{
			ID: request.GetSessionId(), ConversationID: conversationID, OwnerKey: ownerKey,
			Configuration: wire, Model: request.GetSpec().GetModel(), Effort: request.GetSpec().GetReasoningEffort(),
			SourceID: uuid.NewString(), SetupState: setupState,
		}
		if err := q.InsertSession(ctx, sqlcdb.InsertSessionParams{
			SessionID: opened.ID, ConversationID: opened.ConversationID, AccountUID: legacyAccountUID(opened.OwnerKey),
			ServiceSpiffeID: serviceSPIFFEID(opened.OwnerKey), Configuration: opened.Configuration, Model: opened.Model,
			Effort: opened.Effort, SourceID: opened.SourceID, SetupState: int32(setupState),
		}); err != nil {
			return err
		}
		if _, err := s.appendEvent(ctx, tx, opened, &eventpb.Event{Observation: &eventpb.Event_ExecutionProgress{
			ExecutionProgress: &eventpb.ExecutionProgress{OperationId: opened.ID, Kind: eventpb.ExecutionProgress_KIND_SESSION, Phase: eventpb.ExecutionProgress_PHASE_OPENED},
		}}); err != nil {
			return err
		}
		if setupState != sessionpb.SetupState_SETUP_STATE_RUNNING {
			if _, err := s.appendEvent(ctx, tx, opened, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}); err != nil {
				return err
			}
		} else {
			return notifyWork(ctx, tx)
		}
		return nil
	})
	return opened, err
}

func (s *Store) GetSession(ctx context.Context, id, ownerKey string) (*Session, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	return getSession(ctx, s.db, id, ownerKey)
}

func getSession(ctx context.Context, db sqlcdb.DBTX, id, ownerKey string) (*Session, error) {
	session, err := sessionResult(sqlcdb.New(db).GetSession(ctx, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, err
	}
	if ownerKey != "" && session.OwnerKey != ownerKey {
		return nil, ErrForbidden
	}
	return session, nil
}

// CodeSessionEpoch returns the durable logical JavaScript-session generation for a live owner.
func (s *Store) CodeSessionEpoch(ctx context.Context, owner Owner) (int, error) {
	var epoch int
	err := s.transaction(ctx, "sampler.code_session_epoch", func(ctx context.Context, tx *sql.Tx) error {
		return lockOwnerField(ctx, tx, owner, "code_session_epoch", &epoch)
	})
	return epoch, err
}

// StampCodeHostInstance records a host generation only after a logical session has opened.
// A changed marker must first be reconciled before any cell is dispatched on the new host.
func (s *Store) StampCodeHostInstance(ctx context.Context, owner Owner, instanceID string) error {
	if _, err := uuid.Parse(instanceID); err != nil {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.stamp_code_host_instance", func(ctx context.Context, tx *sql.Tx) error {
		var previous sql.NullString
		if err := lockOwnerField(ctx, tx, owner, "code_host_instance", &previous); err != nil {
			return err
		}
		if previous.Valid {
			if previous.String != instanceID {
				return codemode.ErrHostInstanceChanged
			}
			return nil
		}
		return sqlcdb.New(tx).SetCodeHostInstance(ctx, instanceID, owner.ConversationID)
	})
}

// Decode a fresh copy so callers can overlay live state without changing the retained launch.
func (session *Session) configurationWithIdentity() (*sessionconfig.Configuration, error) {
	if session == nil {
		return nil, protocol.ErrInvalid
	}
	request := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(session.Configuration, request); err != nil {
		return nil, fmt.Errorf("decode stored session configuration: %w", err)
	}
	identity := request.GetExecutionIdentity()
	if identity == nil || identity.GetName() == "" || identity.GetUid() == "" {
		return nil, protocol.ErrInvalid
	}
	return request, nil
}

// ExecutionIdentity reads the execution Identity from the retained launch request.
func (session *Session) ExecutionIdentity() (*identitypb.Identity, error) {
	request, err := session.configurationWithIdentity()
	if err != nil {
		return nil, err
	}
	return request.GetExecutionIdentity(), nil
}

func Describe(session *Session) (*sampleradminpb.SessionDescription, error) {
	request, err := session.configurationWithIdentity()
	if err != nil {
		return nil, err
	}
	spec := request.GetSpec()
	if spec == nil {
		return nil, protocol.ErrInvalid
	}
	spec.Model, spec.ReasoningEffort = session.Model, session.Effort
	state := sessionpb.HarnessState_HARNESS_STATE_RUNNING
	if session.Blocked || session.SetupState == sessionpb.SetupState_SETUP_STATE_RUNNING {
		state = sessionpb.HarnessState_HARNESS_STATE_STOPPED
	}
	outcome := sessionpb.LaunchOutcome_LAUNCH_OUTCOME_STARTED
	if session.SetupState == sessionpb.SetupState_SETUP_STATE_RUNNING {
		outcome = sessionpb.LaunchOutcome_LAUNCH_OUTCOME_PENDING
	} else if session.SetupState == sessionpb.SetupState_SETUP_STATE_FAILED || session.SetupState == sessionpb.SetupState_SETUP_STATE_INTERRUPTED {
		outcome = sessionpb.LaunchOutcome_LAUNCH_OUTCOME_FAILED
	}
	attached := &sessionpb.Attached{
		SessionId: session.ID, Spec: spec, LastCursor: session.Cursor,
		HarnessState: state, SetupState: session.SetupState, LaunchOutcome: outcome,
		ExecutionIdentity: request.GetExecutionIdentity(),
	}
	if session.ActiveTurn != nil {
		attached.ActiveTurnId = *session.ActiveTurn
	}
	var incarnationUID *string
	if value := request.GetExpectedIncarnationUid(); value != "" {
		incarnationUID = &value
	}
	attached.IncarnationUid = incarnationUID
	blockedReason := ""
	if session.BlockedReason != nil {
		blockedReason = *session.BlockedReason
	}
	return &sampleradminpb.SessionDescription{
		Attached: attached, Executor: request.GetExecutor(),
		ExpectedIncarnationUid: request.GetExpectedIncarnationUid(), Blocked: session.Blocked,
		BlockedReason: blockedReason,
	}, nil
}

// Service owners use a separate column; a certificate never supplies an account UID.
func legacyAccountUID(owner string) string {
	if strings.HasPrefix(owner, "spiffe://") {
		return ""
	}
	return owner
}

func serviceSPIFFEID(owner string) *string {
	if strings.HasPrefix(owner, "spiffe://") {
		return &owner
	}
	return nil
}
