package store

import (
	"bytes"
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
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"k8s.io/utils/ptr"
)

type Session struct {
	Continuation                               *harnesshostpb.NativeContinuation
	ActivityLive                               bool
	Activity                                   []byte
	Version                                    int64
	SessionID, EnvironmentName, EnvironmentUID string
	Placement                                  placement.SessionPlacement
	PlacementGeneration                        int64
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

// sessionFrom converts a generated Session read: every one selects the same columns as GetSession.
func sessionFrom(row sqlcdb.GetSessionRow) (*Session, error) {
	r := row.Session
	o := &Session{
		SessionID: r.SessionID, EnvironmentName: r.SandboxName, EnvironmentUID: r.SandboxUID,
		WakeFromIncarnation: optionalString(r.WakeFromIncarnation), WakeRequestedAt: optionalTime(r.WakeRequestedAt),
		SetupScript: optionalString(r.SetupScript), State: dispatcherpb.SessionStatus_Materialization(r.StateValue),
		Reason: r.Reason.String, Traceparent: r.Traceparent, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		EnvironmentDeletedAt: optionalTime(r.EnvironmentDeletedAt), Version: r.Version, Activity: r.Activity,
		ActivityLive: row.ActivityLive, ClosedAt: optionalTime(r.ClosedAt), ArchivedAt: optionalTime(r.ArchivedAt),
		RetainDetachedInput: r.RetainDetachedInput, creationSpec: r.CreationSpec, PlacementGeneration: row.PlacementGeneration,
	}
	if r.NativeContinuation != nil {
		o.Continuation = &harnesshostpb.NativeContinuation{}
		if err := proto.Unmarshal(r.NativeContinuation, o.Continuation); err != nil {
			return nil, err
		}
	}
	if r.ExecutionIdentityName.Valid != (r.ExecutionIdentityUID != nil) {
		return nil, errors.New("Session execution identity is incomplete")
	}
	if !r.ExecutionIdentityName.Valid || r.ExecutionIdentityName.String == "" {
		return nil, errors.New("Session execution identity is missing")
	}
	o.ExecutionIdentity = &identitypb.Identity{Name: r.ExecutionIdentityName.String, Uid: r.ExecutionIdentityUID.String()}
	var err error
	o.Attribution, err = scanAttribution(r.CreatorIdentityName, r.CreatorIdentityUID, r.CreatorIdentityPodName, r.CreatorIdentityPodUID)
	if err != nil {
		return nil, err
	}
	// A legacy Session attributed only through retired columns reads as unattributed.
	o.Attribution, err = serviceProof{
		actor: r.ServiceSpiffeID, name: r.DelegatedIdentityName, uid: r.DelegatedIdentityUID,
		requestID: r.ActionRequestID, executionID: r.ActionExecutionID,
	}.attribution(o.Attribution)
	if err != nil {
		return nil, err
	}
	o.DeliveryBlocker, err = unmarshalDeliveryBlocker(r.DeliveryBlocker)
	if err != nil {
		return nil, err
	}
	o.WakeAssessment, err = unmarshalWakeAssessment(r.WakeAssessment)
	if err != nil {
		return nil, err
	}
	o.Spec, err = storedSpec(r.Spec)
	if err != nil {
		return nil, err
	}
	o.Placement = placement.PlacementOf(o.Spec)
	if o.Placement == "" {
		return nil, errors.New("stored Session has no placement")
	}
	if o.EnvironmentName == "" || sessionplacement.TargetUID(o.Spec.GetPlacement()) != o.EnvironmentUID {
		return nil, errors.New("stored Session placement disagrees with executor projection")
	}
	return o, nil
}

func sessionsFrom[Row ~struct {
	Session             sqlcdb.Session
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
	row, err := q.GetSessionForCaller(ctx, sqlcdb.GetSessionForCallerParams{
		SessionID: id, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

// shareSessionForCaller is readSessionForCaller holding the Session row FOR SHARE.
func shareSessionForCaller(ctx context.Context, q *sqlcdb.Queries, id string, caller Caller) (*Session, error) {
	scope := ScopeOf(caller)
	row, err := q.GetSessionForCallerForShare(ctx, sqlcdb.GetSessionForCallerForShareParams{
		SessionID: id, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

// lockSessionForCaller is readSessionForCaller holding the Session row FOR UPDATE.
func lockSessionForCaller(ctx context.Context, q *sqlcdb.Queries, id string, caller Caller) (*Session, error) {
	scope := ScopeOf(caller)
	row, err := q.GetSessionForCallerForUpdate(ctx, sqlcdb.GetSessionForCallerForUpdateParams{
		SessionID: id, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

// CreateSessionWithAdmissionCheck stores the immutable execution Identity separately from the verified
// caller attribution. Retrying a concurrently inserted session requires retained read authority.
func (s *Store) CreateSessionWithAdmissionCheck(ctx context.Context, sessionID, environmentName, environmentUID string, placement placement.SessionPlacement, spec *sessionpb.SessionSpec, setupScript *string, execution SessionExecution, caller Caller, check func(context.Context) error) (*Session, error) {
	if callerAttribution(caller) == nil {
		return nil, errors.New("creator identity is required")
	}
	if err := ValidateCaller(caller); err != nil {
		return nil, err
	}
	if identity := execution.Identity; identity != nil && (identity.GetName() == "" || identity.GetUid() == "") {
		return nil, errors.New("execution identity requires a name and UID")
	}
	return s.openSession(ctx, sessionID, environmentName, environmentUID, placement, spec, setupScript, execution, caller, check)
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

// Decode the retired nested target before discarding any retired fields.
// Normalize in memory only. After a handoff creation_spec still contains the
// original bytes and remains the authority for idempotent creation.
func storedSpec(data []byte) (*sessionpb.SessionSpec, error) {
	spec := &sessionpb.SessionSpec{}
	if err := proto.Unmarshal(data, spec); err != nil {
		return nil, err
	}
	if !sessionplacement.SetTargetUID(spec.Placement, sessionplacement.TargetUID(spec.Placement)) {
		return nil, errors.New("invalid stored Session placement")
	}
	return normalizeSpec(spec)
}

func normalizeSpec(spec *sessionpb.SessionSpec) (*sessionpb.SessionSpec, error) {
	// Ignore only reserved SessionSpec fields (including old sampler metadata).
	// Keep other unknown fields in the immutable receipt and across handoffs.
	msg := spec.ProtoReflect()
	var keep []byte
	for wire := msg.GetUnknown(); len(wire) > 0; {
		num, _, n := protowire.ConsumeField(wire)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		if !msg.Descriptor().ReservedRanges().Has(num) {
			keep = append(keep, wire[:n]...)
		}
		wire = wire[n:]
	}
	msg.SetUnknown(keep)
	return spec, nil
}

func (o *Session) MatchRequest(placement placement.SessionPlacement, identity *identitypb.Identity, spec *sessionpb.SessionSpec, setupScript *string) error {
	if spec == nil || !SameIdentity(o.ExecutionIdentity, identity) || o.Placement != placement || !ptr.Equal(o.SetupScript, setupScript) {
		return ErrSessionConflict
	}
	original := o.Spec
	if o.creationSpec != nil {
		var err error
		original, err = storedSpec(o.creationSpec)
		if err != nil {
			return err
		}
	}
	spec = proto.CloneOf(spec)
	if !sessionplacement.SetTargetUID(spec.Placement, sessionplacement.TargetUID(spec.Placement)) {
		return ErrSessionConflict
	}
	spec, err := normalizeSpec(spec)
	if err != nil {
		return err
	}
	oldBytes, err := Wire(original)
	if err != nil {
		return err
	}
	data, err := Wire(spec)
	if err != nil {
		return err
	}
	if !bytes.Equal(oldBytes, data) {
		return ErrSessionConflict
	}
	return nil
}

func (s *Store) openSession(ctx context.Context, sessionID, environmentName, environmentUID string, sessionPlacement placement.SessionPlacement, spec *sessionpb.SessionSpec, setupScript *string, execution SessionExecution, caller Caller, check func(context.Context) error) (*Session, error) {
	if sessionID == "" || environmentName == "" || spec == nil {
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
	spec = proto.CloneOf(spec)
	if sessionplacement.TargetUID(spec.Placement) != environmentUID || !sessionplacement.SetTargetUID(spec.Placement, environmentUID) {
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
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := s.lockLiveEnvironment(ctx, q, environmentUID); err != nil {
			return err
		}
		if err := sessionLock(ctx, q, sessionID); err != nil {
			return err
		}
		existing, err := getSession(ctx, q, sessionID)
		if err == nil {
			if err := existing.AuthorizeCreateRetry(caller); err != nil {
				return err
			}
			if err := existing.MatchRequest(sessionPlacement, execution.Identity, spec, setupScript); err != nil {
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
			SessionID: sessionID, SandboxName: environmentName, SandboxUID: environmentUID, Spec: data,
			SetupScript: ptrString(setupScript), StateValue: int32(SessionWaitingState),
			Traceparent: observability.Traceparent(ctx), WakeAssessment: wakeAssessment,
			ExecutionIdentityName: execution.Identity.GetName(), ExecutionIdentityUID: execution.Identity.GetUid(),
			CreatorIdentityName: attribution.identityName, CreatorIdentityUID: attribution.identityUID,
			CreatorIdentityPodName: attribution.podName, CreatorIdentityPodUID: attribution.podUID,
			ServiceSpiffeID: attribution.service.actor, DelegatedIdentityName: attribution.service.name,
			DelegatedIdentityUID: attribution.service.uid, ActionRequestID: attribution.service.requestID,
			ActionExecutionID: attribution.service.executionID,
		})
		if threadIDConflict(err) {
			return ErrThreadIDInUse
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
		After: after, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows)
}

// EnvironmentSessions limits a catalog invalidation to the affected incarnation.
func (s *Store) EnvironmentSessions(ctx context.Context, environmentUID string) ([]string, error) {
	return s.q.SandboxSessions(ctx, environmentUID)
}

func ptrString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}
