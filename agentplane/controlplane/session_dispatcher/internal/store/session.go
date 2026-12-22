package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/protobuf/proto"
	"k8s.io/utils/ptr"
)

type Session struct {
	Continuation                       *harnesshostpb.NativeContinuation
	ActivityLive                       bool
	Activity                           []byte
	Version                            int64
	SessionID, SandboxName, SandboxUID string
	Placement                          placement.SessionPlacement
	PlacementGeneration                int64
	// ExecutionIdentity is the exact Identity incarnation the Session's Sandbox named at creation.
	// It is immutable.
	ExecutionIdentity    *identitypb.Identity
	Attribution          Attribution
	WakeFromIncarnation  *string
	WakeRequestedAt      *time.Time
	Spec                 *sessionpb.SessionSpec
	SetupScript          *string
	State                dispatcherpb.SessionStatus_Materialization
	Reason               string
	DeliveryBlocker      *environmentpb.DeliveryBlocker
	WakeAssessment       *environmentpb.WakeAssessment
	Traceparent          string
	CreatedAt, UpdatedAt time.Time
	EnvironmentDeletedAt *time.Time
	RetainDetachedInput  bool
	creationSpec         []byte
	// ClosedAt is when the Session was closed; nil while its admission is open.
	ClosedAt   *time.Time
	ArchivedAt *time.Time
}

const sessionColumns = `session_id, sandbox_name, sandbox_uid::text, wake_from_incarnation, wake_requested_at,
	spec, setup_script, COALESCE(state_value,0), reason, traceparent, created_at, updated_at,
	delivery_blocker, wake_assessment, environment_deleted_at, execution_identity_name, execution_identity_uid::text,
	creator_identity_name, creator_identity_uid, creator_identity_pod_name, creator_identity_pod_uid,
	service_spiffe_id, delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id,
	version, activity, COALESCE((sandbox_uid,activity_epoch) IN (SELECT sandbox_uid,stream_epoch FROM sandbox_activity_watch WHERE holder IS NOT NULL AND expires_at > clock_timestamp()) OR activity_epoch IN (SELECT stream_epoch FROM sandbox_activity_watch WHERE central_sampler AND holder IS NOT NULL AND expires_at > clock_timestamp()), false),
	closed_at, archived_at, native_continuation, retain_detached_input, creation_spec,
	(SELECT p.generation FROM session_placement p WHERE p.session_id=session.session_id
	 AND p.environment_name=session.sandbox_name AND p.environment_uid=session.sandbox_uid)`

func scanSession(row interface{ Scan(...any) error }) (*Session, error) {
	o := &Session{}
	var incarnation, script, reason sql.NullString
	var wakeAt, environmentDeletedAt, closedAt, archivedAt sql.NullTime
	var identityName, identityUID sql.NullString
	var creatorIdentityName, creatorIdentityUID, creatorIdentityPodName, creatorIdentityPodUID sql.NullString
	var spec, blockerBytes, wakeBytes, pin []byte
	var service serviceProof
	err := row.Scan(&o.SessionID, &o.SandboxName, &o.SandboxUID, &incarnation, &wakeAt, &spec, &script, &o.State,
		&reason, &o.Traceparent, &o.CreatedAt, &o.UpdatedAt, &blockerBytes, &wakeBytes, &environmentDeletedAt,
		&identityName, &identityUID, &creatorIdentityName, &creatorIdentityUID, &creatorIdentityPodName, &creatorIdentityPodUID,
		&service.actor, &service.name, &service.uid, &service.requestID, &service.executionID,
		&o.Version, &o.Activity, &o.ActivityLive, &closedAt, &archivedAt, &pin, &o.RetainDetachedInput, &o.creationSpec, &o.PlacementGeneration)
	if err != nil {
		return nil, err
	}
	if pin != nil {
		o.Continuation = &harnesshostpb.NativeContinuation{}
		if err := proto.Unmarshal(pin, o.Continuation); err != nil {
			return nil, err
		}
	}
	if identityName.Valid != identityUID.Valid {
		return nil, errors.New("Session execution identity is incomplete")
	}
	if !identityName.Valid || identityName.String == "" || identityUID.String == "" {
		return nil, errors.New("Session execution identity is missing")
	}
	o.ExecutionIdentity = &identitypb.Identity{Name: identityName.String, Uid: identityUID.String}
	o.Attribution, err = scanAttribution(creatorIdentityName, creatorIdentityUID, creatorIdentityPodName, creatorIdentityPodUID)
	if err != nil {
		return nil, err
	}
	// A legacy Session attributed only through retired columns reads as unattributed.
	o.Attribution, err = service.attribution(o.Attribution)
	if err != nil {
		return nil, err
	}
	if incarnation.Valid {
		o.WakeFromIncarnation = &incarnation.String
	}
	if wakeAt.Valid {
		o.WakeRequestedAt = &wakeAt.Time
	}
	if environmentDeletedAt.Valid {
		o.EnvironmentDeletedAt = &environmentDeletedAt.Time
	}
	if closedAt.Valid {
		o.ClosedAt = &closedAt.Time
	}
	if archivedAt.Valid {
		o.ArchivedAt = &archivedAt.Time
	}
	if script.Valid {
		o.SetupScript = &script.String
	}
	if reason.Valid {
		o.Reason = reason.String
	}
	o.DeliveryBlocker, err = unmarshalDeliveryBlocker(blockerBytes)
	if err != nil {
		return nil, err
	}
	o.WakeAssessment, err = unmarshalWakeAssessment(wakeBytes)
	if err != nil {
		return nil, err
	}
	o.Spec = &sessionpb.SessionSpec{}
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(spec, o.Spec); err != nil {
		return nil, err
	}
	o.Placement = placement.PlacementOf(o.Spec)
	if o.Placement == "" {
		return nil, errors.New("stored Session has no placement")
	}
	target := sessionplacement.Target(o.Spec.GetPlacement())
	if target.GetName() != o.SandboxName || target.GetUid() != o.SandboxUID {
		return nil, errors.New("stored Session placement disagrees with executor projection")
	}
	return o, nil
}

// CreateSessionWithAdmissionCheck stores the immutable execution Identity separately from the verified
// caller attribution. Retrying a concurrently inserted session requires retained read authority.
func (s *Store) CreateSessionWithAdmissionCheck(ctx context.Context, sessionID, sandboxName, sandboxUID string, placement placement.SessionPlacement, spec *sessionpb.SessionSpec, setupScript *string, execution SessionExecution, caller Caller, check func(context.Context) error) (*Session, error) {
	if callerAttribution(caller) == nil {
		return nil, errors.New("creator identity is required")
	}
	if err := ValidateCaller(caller); err != nil {
		return nil, err
	}
	if identity := execution.Identity; identity != nil && (identity.GetName() == "" || identity.GetUid() == "") {
		return nil, errors.New("execution identity requires a name and UID")
	}
	return s.openSession(ctx, sessionID, sandboxName, sandboxUID, placement, spec, setupScript, execution, caller, check)
}

// authorizeRetry uses retained read authority: a receipt retry performs no new execution.
func (o *Session) authorizeRetry(caller Caller) error {
	switch c := caller.(type) {
	case ServiceCaller:
		return nil
	case IdentityCaller:
		if SameIdentity(o.ExecutionIdentity, c.Identity) {
			return nil
		}
	}
	return ErrNotFound
}

// AuthorizeCreateRetry adds exact creator recovery for Identity-created Sessions. It is used only
// by CreateSession receipt recovery and the transactional duplicate path; ordinary Session reads
// continue to authorize against the immutable execution Identity.
func (o *Session) AuthorizeCreateRetry(caller Caller) error {
	switch c := caller.(type) {
	case ServiceCaller:
		return o.authorizeRetry(caller)
	case IdentityCaller:
		var creator *identitypb.Identity
		switch attribution := o.Attribution.(type) {
		case *IdentityAttribution:
			creator = attribution.Identity
		case *ServiceAttribution:
			creator = attribution.Identity
		}
		if creator != nil && SameIdentity(creator, c.Identity) {
			return nil
		}
	}
	return ErrNotFound
}

func (o *Session) CreationEnvironmentName() (string, error) {
	if o.creationSpec == nil {
		return o.SandboxName, nil
	}
	var spec sessionpb.SessionSpec
	if err := proto.Unmarshal(o.creationSpec, &spec); err != nil {
		return "", err
	}
	return sessionplacement.Target(spec.GetPlacement()).GetName(), nil
}

func (o *Session) MatchRequest(sandboxName, sandboxUID string, placement placement.SessionPlacement, identity *identitypb.Identity, spec *sessionpb.SessionSpec, setupScript *string) error {
	if spec == nil || !SameIdentity(o.ExecutionIdentity, identity) {
		return ErrSessionConflict
	}
	oldBytes, err := Wire(o.Spec)
	if err != nil {
		return err
	}
	data, err := Wire(spec)
	if err != nil {
		return err
	}
	if o.creationSpec != nil {
		oldBytes = o.creationSpec
	}
	target := sessionplacement.Target(spec.GetPlacement())
	if target.GetName() != sandboxName || target.GetUid() != sandboxUID || o.Placement != placement || !bytes.Equal(oldBytes, data) || !ptr.Equal(o.SetupScript, setupScript) {
		return ErrSessionConflict
	}
	return nil
}

func (s *Store) openSession(ctx context.Context, sessionID, sandboxName, sandboxUID string, sessionPlacement placement.SessionPlacement, spec *sessionpb.SessionSpec, setupScript *string, execution SessionExecution, caller Caller, check func(context.Context) error) (*Session, error) {
	if sessionID == "" || sandboxName == "" || spec == nil {
		return nil, errors.New("session_id, sandbox and spec are required")
	}
	if execution.Identity == nil || execution.Identity.GetName() == "" || execution.Identity.GetUid() == "" {
		return nil, errors.New("new Session requires a complete execution Identity")
	}
	if err := ValidateCaller(caller); err != nil {
		return nil, err
	}
	if !sessionPlacement.MatchesSpec(spec) {
		return nil, errors.New("Session placement does not match spec")
	}
	target := sessionplacement.Target(spec.GetPlacement())
	if target.GetName() != sandboxName || target.GetUid() != sandboxUID {
		return nil, errors.New("Session placement does not match executor projection")
	}
	data, err := Wire(spec)
	if err != nil {
		return nil, err
	}
	wakeAssessment, err := Wire(initialWakeAssessment())
	if err != nil {
		return nil, err
	}
	var result *Session
	err = transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := lockLiveSandbox(ctx, tx, sandboxUID, s.SharedEnvironments); err != nil {
			return err
		}
		if err := sessionLock(ctx, tx, sessionID); err != nil {
			return err
		}
		existing, err := scanSession(tx.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM session WHERE session_id=$1", sessionID))
		if err == nil {
			if err := existing.AuthorizeCreateRetry(caller); err != nil {
				return err
			}
			if err := existing.MatchRequest(sandboxName, sandboxUID, sessionPlacement, execution.Identity, spec, setupScript); err != nil {
				return err
			}
			result = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if check != nil {
			if err := check(ctx); err != nil {
				return err
			}
		}
		arguments := append([]any{
			sessionID, sandboxName, sandboxUID, data, setupScript, SessionWaitingState,
			observability.Traceparent(ctx), wakeAssessment, execution.Identity.GetName(), execution.Identity.GetUid(),
		}, attributionValues(callerAttribution(caller))...)
		_, err = tx.ExecContext(ctx, `INSERT INTO session
			(session_id,sandbox_name,sandbox_uid,spec,setup_script,state_value,traceparent,created_at,updated_at,wake_assessment,
			 execution_identity_name,execution_identity_uid,
			 creator_identity_name,creator_identity_uid,creator_identity_pod_name,creator_identity_pod_uid,
			 service_spiffe_id,delegated_identity_name,delegated_identity_uid,action_request_id,action_execution_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now(),now(),$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`, arguments...)
		if threadIDConflict(err) {
			return ErrThreadIDInUse
		}
		if err != nil {
			return err
		}
		// Read after the insert trigger has attached the initial placement. A missing or
		// mismatched host makes the generation NULL and aborts this transaction.
		result, err = scanSession(tx.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM session WHERE session_id=$1", sessionID))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO session_mailbox (session_id) VALUES ($1)", sessionID); err != nil {
			return err
		}
		return notify(ctx, tx, sessionID)
	})
	return result, err
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	o, err := scanSession(s.DB.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM session WHERE session_id=$1", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return o, err
}

// sessionForCaller is the query reading Session id if caller may read it.
func sessionForCaller(id string, caller Caller) (string, []any) {
	scope, arguments := OwnerScope(caller, "", 2)
	return "SELECT " + sessionColumns + " FROM session WHERE session_id=$1 AND " + scope, append([]any{id}, arguments...)
}

func (s *Store) GetSessionForCaller(ctx context.Context, id string, caller Caller) (*Session, error) {
	query, arguments := sessionForCaller(id, caller)
	session, err := scanSession(s.DB.QueryRowContext(ctx, query, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return session, err
}

func (s *Store) ListSessionsForCaller(ctx context.Context, after string, limit int, caller Caller) ([]*Session, error) {
	scope, arguments := OwnerScope(caller, "", 3)
	return s.querySessions(ctx, `SELECT `+sessionColumns+` FROM session
		WHERE session_id > $1 AND `+scope+` ORDER BY session_id LIMIT $2`, append([]any{after, limit}, arguments...)...)
}

func (s *Store) querySessions(ctx context.Context, query string, args ...any) ([]*Session, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*Session
	for rows.Next() {
		row, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// SandboxSessions limits a catalog invalidation to the affected incarnation.
func (s *Store) SandboxSessions(ctx context.Context, sandboxUID string) ([]string, error) {
	return postgres.QueryColumn[string](ctx, s.DB, `SELECT session_id FROM session WHERE sandbox_uid=$1 AND environment_deleted_at IS NULL`, sandboxUID)
}
