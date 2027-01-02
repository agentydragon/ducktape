package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/protobuf/proto"
	"k8s.io/utils/ptr"
)

type Session struct {
	Continuation              *harnesshostpb.NativeContinuation
	ActivityLive              bool
	Activity                  []byte
	Version                   int64
	SessionID, EnvironmentUID string
	Placement                 placement.SessionPlacement
	PlacementGeneration       int64
	// ExecutionIdentity is the exact Identity incarnation chosen at Session creation. It is immutable.
	ExecutionIdentity    *identitypb.Identity
	Attribution          Attribution
	WakeFromIncarnation  *string
	WakeRequestedAt      *time.Time
	Spec                 *sessionpb.SessionSpec
	Options              *dispatcherpb.SessionOptions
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
	creationOptions      []byte
	// ClosedAt is when the Session was closed; nil while its admission is open.
	ClosedAt   *time.Time
	ArchivedAt *time.Time
}

// sessionFrom converts a generated Session read: every one selects the same columns as GetSession.
func sessionFrom(row sqlcdb.GetSessionRow) (*Session, error) {
	r := row.SessionRecord
	o := &Session{
		SessionID: r.SessionID, EnvironmentUID: ptr.Deref(r.EnvironmentUID, ""),
		WakeFromIncarnation: optionalString(r.WakeFromIncarnation), WakeRequestedAt: optionalTime(r.WakeRequestedAt),
		SetupScript: optionalString(r.SetupScript), State: dispatcherpb.SessionStatus_Materialization(r.StateValue),
		Reason: r.Reason.String, Traceparent: r.Traceparent, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		EnvironmentDeletedAt: optionalTime(r.EnvironmentDeletedAt), Version: r.Version, Activity: r.Activity,
		ActivityLive: row.ActivityLive, ClosedAt: optionalTime(r.ClosedAt), ArchivedAt: optionalTime(r.ArchivedAt),
		RetainDetachedInput: r.RetainDetachedInput, creationSpec: r.CreationSpec, creationOptions: r.CreationOptions,
		PlacementGeneration: row.PlacementGeneration,
	}
	if r.NativeContinuation != nil {
		o.Continuation = &harnesshostpb.NativeContinuation{}
		if err := proto.Unmarshal(r.NativeContinuation, o.Continuation); err != nil {
			return nil, err
		}
	}
	if r.ExecutionIdentityUID == nil {
		return nil, errors.New("Session execution identity is missing")
	}
	o.ExecutionIdentity = &identitypb.Identity{Uid: r.ExecutionIdentityUID.String()}
	var err error
	o.Attribution, err = scanAttribution(r.CreatorIdentityUID, r.CreatorIdentityPodName, r.CreatorIdentityPodUID)
	if err != nil {
		return nil, err
	}
	o.Attribution, err = serviceProof{
		actor: r.ServiceSpiffeID, uid: r.DelegatedIdentityUID,
		requestID: r.ActionRequestID, executionID: r.ActionExecutionID,
	}.attribution(o.Attribution)
	if err != nil {
		return nil, err
	}
	if o.Attribution == nil {
		return nil, errors.New("Session records no creator")
	}
	o.DeliveryBlocker = deliveryBlocker(r.DeliveryBlockerKind)
	o.WakeAssessment, err = unmarshalWakeAssessment(r.WakeAssessment)
	if err != nil {
		return nil, err
	}
	o.Spec, err = storedSpec(r.Spec)
	if err != nil {
		return nil, err
	}
	o.Options = &dispatcherpb.SessionOptions{}
	if err := proto.Unmarshal(r.Options, o.Options); err != nil {
		return nil, err
	}
	o.Placement = placement.PlacementOf(o.Spec)
	if o.Placement == "" {
		return nil, errors.New("stored Session has no placement")
	}
	if sessionplacement.TargetUID(o.Spec.GetPlacement()) != o.EnvironmentUID {
		return nil, errors.New("stored Session placement disagrees with executor projection")
	}
	return o, nil
}

func sessionsFrom[Row ~struct {
	SessionRecord       sqlcdb.SessionRecord
	ActivityLive        bool
	PlacementGeneration int64
}](rows []Row) ([]*Session, error) {
	var result []*Session
	for _, row := range rows {
		session, err := sessionFrom(sqlcdb.GetSessionRow(row))
		if err != nil {
			return nil, err
		}
		result = append(result, session)
	}
	return result, nil
}

func getSession(ctx context.Context, q *sqlcdb.Queries, id string) (*Session, error) {
	row, err := q.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	return sessionFrom(row)
}

// readSessionForCaller reads Session id if caller may read it, sql.ErrNoRows otherwise.
func readSessionForCaller(ctx context.Context, q *sqlcdb.Queries, id string, caller Caller) (*Session, error) {
	scope := ScopeOf(caller)
	row, err := q.GetSessionForCaller(ctx, id, scope.Privileged, scope.UIDs)
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

// shareSessionForCaller is readSessionForCaller holding the Session row FOR SHARE.
func shareSessionForCaller(ctx context.Context, q *sqlcdb.Queries, id string, caller Caller) (*Session, error) {
	scope := ScopeOf(caller)
	row, err := q.GetSessionForCallerForShare(ctx, id, scope.Privileged, scope.UIDs)
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

// lockSessionForCaller is readSessionForCaller holding the Session row FOR UPDATE.
func lockSessionForCaller(ctx context.Context, q *sqlcdb.Queries, id string, caller Caller) (*Session, error) {
	scope := ScopeOf(caller)
	row, err := q.GetSessionForCallerForUpdate(ctx, id, scope.Privileged, scope.UIDs)
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

// CreateSessionWithAdmissionCheck stores the immutable execution Identity separately from the verified
// caller attribution. Retrying a concurrently inserted session requires retained read authority.
func (s *Store) CreateSessionWithAdmissionCheck(ctx context.Context, sessionID, environmentUID string, placement placement.SessionPlacement, spec *sessionpb.SessionSpec, setupScript *string, options *dispatcherpb.SessionOptions, execution SessionExecution, caller Caller, check func(context.Context) error) (*Session, error) {
	if callerAttribution(caller) == nil {
		return nil, errors.New("creator identity is required")
	}
	if err := ValidateCaller(caller); err != nil {
		return nil, err
	}
	if identity := execution.Identity; identity != nil && identity.GetUid() == "" {
		return nil, errors.New("execution identity requires a UID")
	}
	return s.openSession(ctx, sessionID, environmentUID, placement, spec, setupScript, options, execution, caller, check)
}

// AuthorizeCreateRetry adds exact creator recovery for Identity-created Sessions. It is used only
// by CreateSession receipt recovery and the transactional duplicate path; ordinary Session reads
// continue to authorize against the immutable execution Identity.
func (o *Session) AuthorizeCreateRetry(caller Caller) error {
	if Privileged(caller) {
		return nil
	}
	switch c := caller.(type) {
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

func storedSpec(data []byte) (*sessionpb.SessionSpec, error) {
	spec := &sessionpb.SessionSpec{}
	if err := proto.Unmarshal(data, spec); err != nil {
		return nil, err
	}
	if sessionplacement.TargetUID(spec.Placement) == "" && !sessionplacement.HasNoExecutor(spec.Placement) {
		return nil, errors.New("invalid stored Session placement")
	}
	return spec, nil
}

func (o *Session) MatchRequest(placement placement.SessionPlacement, identityUID string, spec *sessionpb.SessionSpec, setupScript *string, options *dispatcherpb.SessionOptions) error {
	if spec == nil || identityUID == "" || o.ExecutionIdentity.GetUid() != identityUID || o.Placement != placement || !ptr.Equal(o.SetupScript, setupScript) {
		return ErrSessionConflict
	}
	original := o.Spec
	// After a handoff creation_spec holds the spec the Session was created with,
	// which stays the authority for idempotent creation.
	if o.creationSpec != nil {
		var err error
		original, err = storedSpec(o.creationSpec)
		if err != nil {
			return err
		}
	}
	if sessionplacement.TargetUID(spec.Placement) == "" && !sessionplacement.HasNoExecutor(spec.Placement) {
		return ErrSessionConflict
	}
	if !proto.Equal(original, spec) {
		return ErrSessionConflict
	}
	originalOptions := o.Options
	if o.creationOptions != nil {
		originalOptions = new(dispatcherpb.SessionOptions)
		if err := proto.Unmarshal(o.creationOptions, originalOptions); err != nil {
			return err
		}
	}
	if !proto.Equal(normalizedOptions(originalOptions), normalizedOptions(options)) {
		return ErrSessionConflict
	}
	return nil
}

func normalizedOptions(options *dispatcherpb.SessionOptions) *dispatcherpb.SessionOptions {
	if options == nil {
		return &dispatcherpb.SessionOptions{}
	}
	return options
}

func (s *Store) openSession(ctx context.Context, sessionID, environmentUID string, sessionPlacement placement.SessionPlacement, spec *sessionpb.SessionSpec, setupScript *string, options *dispatcherpb.SessionOptions, execution SessionExecution, caller Caller, check func(context.Context) error) (*Session, error) {
	if sessionID == "" || spec == nil {
		return nil, errors.New("session_id and spec are required")
	}
	if execution.Identity.GetUid() == "" {
		return nil, errors.New("new Session requires an execution Identity")
	}
	if err := ValidateCaller(caller); err != nil {
		return nil, err
	}
	if !sessionPlacement.MatchesSpec(spec) {
		return nil, errors.New("Session placement does not match spec")
	}
	if (environmentUID == "" && !sessionplacement.HasNoExecutor(spec.Placement)) || sessionplacement.TargetUID(spec.Placement) != environmentUID {
		return nil, errors.New("Session placement does not match executor projection")
	}
	data, err := Wire(spec)
	if err != nil {
		return nil, err
	}
	optionsData, err := Wire(normalizedOptions(options))
	if err != nil {
		return nil, err
	}
	wakeAssessment, err := Wire(initialWakeAssessment())
	if err != nil {
		return nil, err
	}
	var result *Session
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if environmentUID != "" {
			if err := s.lockLiveEnvironment(ctx, q, environmentUID); err != nil {
				return err
			}
		}
		if err := sessionLock(ctx, q, sessionID); err != nil {
			return err
		}
		existing, err := getSession(ctx, q, sessionID)
		if err == nil {
			if err := existing.AuthorizeCreateRetry(caller); err != nil {
				return err
			}
			if err := existing.MatchRequest(sessionPlacement, execution.Identity.GetUid(), spec, setupScript, options); err != nil {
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
		attribution, err := attributionColumns(callerAttribution(caller))
		if err != nil {
			return err
		}
		err = q.InsertSession(ctx, sqlcdb.InsertSessionParams{
			SessionID: sessionID, EnvironmentUID: environmentUID, Spec: data, Options: optionsData,
			SetupScript: ptrString(setupScript), StateValue: int32(SessionWaitingState),
			Traceparent: observability.Traceparent(ctx), WakeAssessment: wakeAssessment,
			ExecutionIdentityUID: execution.Identity.GetUid(), CreatorIdentityUID: attribution.identityUID,
			CreatorIdentityPodName: attribution.podName, CreatorIdentityPodUID: attribution.podUID,
			ServiceSpiffeID: attribution.service.actor, DelegatedIdentityUID: attribution.service.uid, ActionRequestID: attribution.service.requestID,
			ActionExecutionID: attribution.service.executionID,
		})
		if sessionIDConflict(err) {
			return ErrSessionIDInUse
		}
		if err != nil {
			return err
		}
		// Read after the insert trigger has attached the initial placement. A missing or
		// mismatched host makes the generation NULL and aborts this transaction.
		result, err = getSession(ctx, q, sessionID)
		if err != nil {
			return err
		}
		if err := q.InsertSessionMailbox(ctx, sessionID); err != nil {
			return err
		}
		return notify(ctx, tx, sessionID)
	})
	return result, err
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	o, err := getSession(ctx, s.q, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return o, err
}

// ReadSessionOptions reads only the settings needed at a provider request boundary.
func (s *Store) ReadSessionOptions(ctx context.Context, id string) (*dispatcherpb.SessionOptions, error) {
	data, err := s.q.ReadSessionOptions(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	options := new(dispatcherpb.SessionOptions)
	if err := proto.Unmarshal(data, options); err != nil {
		return nil, err
	}
	return options, nil
}

func (s *Store) SetSessionOptions(ctx context.Context, id string, caller Caller,
	options *dispatcherpb.SessionOptions,
) (*Session, error) {
	data, err := Wire(options)
	if err != nil {
		return nil, err
	}
	var result *Session
	err = s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		locked, err := lockSessionForCaller(ctx, q, id, caller)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		changed, err := q.SetSessionOptions(ctx, data, id)
		if err != nil {
			return err
		}
		if changed == 0 {
			result = locked
			return nil
		}
		result, err = getSession(ctx, q, id)
		return err
	})
	return result, err
}

func (s *Store) GetSessionForCaller(ctx context.Context, id string, caller Caller) (*Session, error) {
	session, err := readSessionForCaller(ctx, s.q, id, caller)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return session, err
}

func (s *Store) ListSessionsForCaller(ctx context.Context, after string, limit int, caller Caller) ([]*Session, error) {
	scope := ScopeOf(caller)
	rows, err := s.q.ListSessionsForCaller(ctx, sqlcdb.ListSessionsForCallerParams{
		After: after, Privileged: scope.Privileged, OwnerUids: scope.UIDs, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows)
}

// EnvironmentSessions limits a catalog invalidation to the affected incarnation.
func (s *Store) EnvironmentSessions(ctx context.Context, environmentUID string) ([]string, error) {
	return s.q.EnvironmentSessions(ctx, environmentUID)
}

func ptrString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}
