package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionstate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// requestRow is a request with the position in history its first non-pending Event gave it.
type requestRow struct {
	RPCMethod string
	ActionRequest
	HistoryAt *time.Time
}

// jsonValue is a JSON column's document, nil when the column holds none. A JSON null is none: the stored
// models read it as absent too.
func jsonValue(column []byte) json.RawMessage {
	if column == nil || string(column) == "null" {
		return nil
	}
	return column
}

// jsonParam is a JSON column's parameter: NULL when there is no document.
func jsonParam(document json.RawMessage) *string {
	if document == nil {
		return nil
	}
	value := string(document)
	return &value
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	converted := t.UTC()
	return &converted
}

func validateAttribution(attribution *DelegationAttribution) error {
	if attribution == nil {
		return nil
	}
	switch actor := attribution.Actor.GetActor().(type) {
	case *action_servicepb.DelegatingActor_ServiceSpiffeId:
		if actor.ServiceSpiffeId == "" {
			return invalid("delegating service SPIFFE ID is required")
		}
	case *action_servicepb.DelegatingActor_ServiceAccount:
		serviceAccount := actor.ServiceAccount
		if serviceAccount == nil || serviceAccount.GetIdentity() == nil ||
			serviceAccount.GetIdentity().GetAccount() == nil || serviceAccount.GetIdentity().GetAccount().GetNamespace() == "" ||
			serviceAccount.GetIdentity().GetAccount().GetName() == "" || serviceAccount.GetIdentity().GetUid() == "" {
			return invalid("delegating ServiceAccount actor needs its account identity")
		}
	default:
		return invalid("delegating actor kind is required")
	}
	switch attribution.Provenance.(type) {
	case SessionProvenance, ConnectionProvenance:
	default:
		return invalid("delegation provenance is required")
	}
	return nil
}

func encodeAttribution(attribution *DelegationAttribution) ([]byte, *uuid.UUID, *uuid.UUID, *uuid.UUID, error) {
	if attribution == nil {
		return nil, nil, nil, nil, nil
	}
	if err := validateAttribution(attribution); err != nil {
		return nil, nil, nil, nil, err
	}
	actor, err := proto.Marshal(&attribution.Actor)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var sessionID, connectionID, connectionGrantID *uuid.UUID
	switch provenance := attribution.Provenance.(type) {
	case SessionProvenance:
		sessionID = &provenance.SessionID
	case ConnectionProvenance:
		connectionID, connectionGrantID = &provenance.ConnectionID, &provenance.GrantID
	}
	return actor, sessionID, connectionID, connectionGrantID, nil
}

func decodeAttribution(actorProto []byte, sessionID, connectionID, connectionGrantID *uuid.UUID) (*DelegationAttribution, error) {
	if actorProto == nil && sessionID == nil && connectionID == nil && connectionGrantID == nil {
		return nil, nil
	}
	if actorProto == nil {
		return nil, fmt.Errorf("delegation provenance has no actor")
	}
	attribution := new(DelegationAttribution)
	if err := proto.Unmarshal(actorProto, &attribution.Actor); err != nil {
		return nil, err
	}
	switch {
	case sessionID != nil && connectionID == nil && connectionGrantID == nil:
		attribution.Provenance = SessionProvenance{SessionID: *sessionID}
	case sessionID == nil && connectionID != nil && connectionGrantID != nil:
		attribution.Provenance = ConnectionProvenance{ConnectionID: *connectionID, GrantID: *connectionGrantID}
	default:
		return nil, fmt.Errorf("delegation attribution needs a Session ID or a Connection and grant ID")
	}
	if err := validateAttribution(attribution); err != nil {
		return nil, err
	}
	return attribution, nil
}

func decodeRequest(row sqlcdb.ActionRequest) (requestRow, error) {
	r := requestRow{RPCMethod: row.RpcMethod, ActionRequest: ActionRequest{
		ID: row.ID, IdempotencyKey: row.IdempotencyKey, Action: ActionIdentity{Group: row.ActionGroup, Name: row.ActionName},
		Title: row.Title, Description: row.Description, Arguments: row.Arguments, Version: row.Version,
		CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(),
		PresentationContract: row.PresentationContract, PresentationBindingID: row.PresentationBindingID,
	}, HistoryAt: utc(row.HistoryAt)}
	switch {
	case row.CallerNamespace != nil && row.CallerName != nil:
		r.Caller = ServiceAccountCaller{Account: ServiceAccount{Namespace: *row.CallerNamespace, Name: *row.CallerName}, UID: row.CallerUID}
	case row.CallerIdentityUID != nil:
		caller := IdentityCaller{Identity: Identity{UID: *row.CallerIdentityUID}}
		if row.CallerIdentityName != nil {
			caller.Identity.Name = *row.CallerIdentityName
		}
		r.Caller = caller
	default:
		r.Caller = UnknownCaller{}
	}
	var err error
	if r.Attribution, err = decodeAttribution(row.DelegationActorProto, row.ProvenanceSessionID, row.ProvenanceConnectionID, row.ProvenanceConnectionGrantID); err != nil {
		return requestRow{}, fmt.Errorf("request %s attribution: %w", r.ID, err)
	}
	if r.ExecutionProfile, err = storedProfile(r.ID, row.ExecutionProfileProto); err != nil {
		return requestRow{}, err
	}
	if err := r.Action.Validate(); err != nil {
		return requestRow{}, fmt.Errorf("request %s typed Action identity: %w", r.ID, err)
	}
	if r.State, err = storedRequestState(r.ID, row.State); err != nil {
		return requestRow{}, err
	}
	return r, nil
}

// storedProfile decodes a request's execution profile snapshot; nil for an unprofiled Action.
func storedProfile(id uuid.UUID, column []byte) (*action_servicepb.ExecutionProfile, error) {
	if column == nil {
		return nil, nil
	}
	stored := &action_servicepb.ExecutionProfile{}
	if err := proto.Unmarshal(column, stored); err != nil {
		return nil, fmt.Errorf("request %s execution profile: %w", id, err)
	}
	if err := validateExecutionProfile(stored, false); err != nil {
		return nil, fmt.Errorf("request %s execution profile: %w", id, err)
	}
	return stored, nil
}

func storedRequestState(id uuid.UUID, stored string) (action_servicepb.ActionState, error) {
	state, known := actionstate.FromStored(stored)
	if !known {
		return state, fmt.Errorf("request %s has unknown state %q", id, stored)
	}
	return state, nil
}

// getRequest is the request with the ID, locked for update when lock is set, or ErrNotFound.
func getRequest(ctx context.Context, q *sql.Tx, id uuid.UUID, lock bool) (requestRow, error) {
	queries := sqlcdb.New(q)
	get := queries.GetRequest
	if lock {
		get = queries.LockRequest
	}
	row, err := get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return requestRow{}, ErrNotFound
	}
	if err != nil {
		return requestRow{}, err
	}
	return decodeRequest(row)
}

// mayBeReadBy is ownedBy for an Owner; an operator and a service reader read every request.
func (r requestRow) mayBeReadBy(principal ReadPrincipal) bool {
	switch principal := principal.(type) {
	case Owner:
		return ownedBy(r.Caller, principal)
	case OperatorPrincipal, ServiceReaderPrincipal, ServiceSVIDReaderPrincipal:
		return true
	default:
		return false
	}
}

// ownedBy preserves a ServiceAccount's name-scoped ownership: its UID pins request provenance but does not change
// read scope. An Identity owns by incarnation.
func ownedBy(caller Caller, owner Owner) bool {
	switch owner := owner.(type) {
	case CallerPrincipal:
		recorded, ok := caller.(ServiceAccountCaller)
		return ok && recorded.Account == owner.Account
	case IdentityPrincipal:
		return caller == IdentityCaller{Identity: owner.Identity}
	default:
		panic(fmt.Sprintf("unknown owner %T", owner))
	}
}

// readable is the request with the ID if the reader may see it; another owner's request is not found.
func readable(ctx context.Context, q *sql.Tx, id uuid.UUID, principal ReadPrincipal) (requestRow, error) {
	row, err := getRequest(ctx, q, id, false)
	if err != nil {
		return requestRow{}, err
	}
	if !row.mayBeReadBy(principal) {
		return requestRow{}, ErrNotFound
	}
	return row, nil
}

// attach reads the Decision and Execution of each request, on the same snapshot as the requests.
func attach(ctx context.Context, q *sql.Tx, rows []requestRow) ([]ActionRequest, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	decisions, err := loadDecisions(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	executions, err := loadExecutions(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	requests := make([]ActionRequest, len(rows))
	for i, row := range rows {
		requests[i] = row.ActionRequest
		requests[i].Decision, requests[i].Execution = decisions[row.ID], executions[row.ID]
	}
	return requests, nil
}

func loadDecisions(ctx context.Context, q *sql.Tx, ids []uuid.UUID) (map[uuid.UUID]*Decision, error) {
	rows, err := sqlcdb.New(q).Decisions(ctx, ids)
	if err != nil {
		return nil, err
	}

	decisions := map[uuid.UUID]*Decision{}
	for _, row := range rows {
		requestID := row.RequestID
		decision := Decision{ID: row.ID, IdempotencyKey: row.IdempotencyKey, DecidedAt: row.DecidedAt}
		verdict, provider := row.Verdict, row.Provider
		issuer, subject, decisionNote := row.OperatorIssuer, row.OperatorSubject, row.DecisionNote
		reasonCode, reasonDescription, evidence := row.ReasonCode, row.ReasonDescription, row.PolicyEvidenceProto
		decision.Verdict = Verdict(verdict)
		if !decision.Verdict.valid() {
			return nil, fmt.Errorf("decision %s has unknown verdict %q", decision.ID, verdict)
		}
		switch provider {
		case operatorProvider:
			if issuer == nil || subject == nil {
				return nil, fmt.Errorf("operator decision %s names no operator", decision.ID)
			}
			decision.Decider = OperatorDecision{
				Operator: OperatorPrincipal{Issuer: *issuer, Subject: *subject}, DecisionNote: decisionNote,
			}
		case policyProvider:
			if reasonCode == nil {
				return nil, fmt.Errorf("policy decision %s has no reason code", decision.ID)
			}
			policy := PolicyDecision{ReasonCode: reasonCodeFromStored(*reasonCode), ReasonDescription: reasonDescription}
			if evidence != nil {
				policy.Evidence, err = decodeStoredPolicyEvidenceProto(evidence)
				if err != nil {
					return nil, fmt.Errorf("decision %s policy_evidence: %w", decision.ID, err)
				}
			}
			decision.Decider = policy
		default:
			return nil, fmt.Errorf("decision %s has unknown provider %q", decision.ID, provider)
		}
		decision.DecidedAt = decision.DecidedAt.UTC()
		decisions[requestID] = &decision
	}
	return decisions, nil
}

func loadExecutions(ctx context.Context, q *sql.Tx, ids []uuid.UUID) (map[uuid.UUID]*Execution, error) {
	rows, err := sqlcdb.New(q).Executions(ctx, ids)
	if err != nil {
		return nil, err
	}

	executions := map[uuid.UUID]*Execution{}
	for _, row := range rows {
		requestID, state, result, failure := row.RequestID, row.State, row.Result, row.Error
		execution := Execution{ID: row.ID, CreatedAt: row.CreatedAt, StartedAt: row.StartedAt, CompletedAt: row.CompletedAt, ReconciledAt: row.ReconciledAt}
		execution.State = ExecutionState(state)
		if !execution.State.valid() {
			return nil, fmt.Errorf("execution %s has unknown state %q", execution.ID, state)
		}
		execution.Result = jsonValue(result)
		if execution.Error, err = decodeExecutionError(failure); err != nil {
			return nil, fmt.Errorf("execution %s: %w", execution.ID, err)
		}
		execution.CreatedAt = execution.CreatedAt.UTC()
		execution.StartedAt, execution.CompletedAt, execution.ReconciledAt =
			utc(execution.StartedAt), utc(execution.CompletedAt), utc(execution.ReconciledAt)
		executions[requestID] = &execution
	}
	return executions, nil
}

func storedState(state action_servicepb.ActionState) string {
	text, known := actionstate.Stored(state)
	if !known {
		panic(fmt.Sprintf("unsupported Action state %v", state))
	}
	return text
}

// advance moves the request to state in the caller's transaction as one transition: a version, an Event and the
// request's first place in history.
func advance(ctx context.Context, tx *sql.Tx, row *requestRow, state action_servicepb.ActionState, at time.Time, actor Principal) error {
	row.State, row.UpdatedAt = state, at
	row.Version++
	if state != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING && row.HistoryAt == nil {
		row.HistoryAt = &at
	}
	if err := sqlcdb.New(tx).AdvanceRequest(ctx, sqlcdb.AdvanceRequestParams{
		ID:        row.ID,
		State:     storedState(state),
		Version:   row.Version,
		UpdatedAt: at,
		HistoryAt: row.HistoryAt,
	}); err != nil {
		return err
	}
	return appendEvent(ctx, tx, *row, actor)
}

// appendEvent records the request's current version and state, and wakes whoever follows the request.
func appendEvent(ctx context.Context, tx *sql.Tx, row requestRow, actor Principal) error {
	var actorProto []byte
	if actor != nil {
		recorded, err := recordedActor(actor)
		if err != nil {
			return err
		}
		principalBytes, err := encodeRecordedPrincipal(recorded)
		if err != nil {
			return err
		}
		if principalBytes != nil {
			actorProto = principalBytes
		}
	}
	if err := sqlcdb.New(tx).AppendEvent(ctx, sqlcdb.AppendEventParams{
		RequestID:  row.ID,
		Sequence:   row.Version,
		State:      storedState(row.State),
		At:         row.UpdatedAt,
		ActorProto: actorProto,
	}); err != nil {
		return err
	}
	return postgres.Notify(ctx, tx, UpdatesChannel, row.ID.String())
}

func recordedActor(principal Principal) (*action_servicepb.Principal, error) {
	switch principal := principal.(type) {
	case CallerPrincipal:
		if principal.ServiceAccountUID == "" {
			return nil, invalid("a recorded caller needs its verified ServiceAccount UID")
		}
		uid := principal.ServiceAccountUID
		return &action_servicepb.Principal{
			Principal: &action_servicepb.Principal_Caller{Caller: principal.Account.Proto()}, CallerUid: &uid,
		}, nil
	case IdentityPrincipal:
		if err := principal.Identity.validate(); err != nil {
			return nil, invalid("%s", err)
		}
		return &action_servicepb.Principal{
			Principal: &action_servicepb.Principal_CallerIdentity{CallerIdentity: principal.Identity.Proto()},
		}, nil
	case OperatorPrincipal:
		return &action_servicepb.Principal{Principal: &action_servicepb.Principal_Operator{Operator: &action_servicepb.Operator{Issuer: principal.Issuer, Subject: principal.Subject}}}, nil
	default:
		return nil, fmt.Errorf("principal %T cannot author an Action event", principal)
	}
}

// Submit stores an admitted request for its owner. A ServiceAccount's UID pins its account incarnation, while
// ownership and its idempotency key remain scoped by namespace/name; an Identity's are scoped by incarnation. A second
// submission under the key is a ConflictIdempotencyKeyUsed, and the original request is read back by key.
func (s *Store) Submit(ctx context.Context, owner Owner, input ActionRequestInput, admission Admission) (ActionRequest, error) {
	if err := input.Validate(); err != nil {
		return ActionRequest{}, err
	}
	// The owner's columns, and the unique key a repeated idempotency key conflicts on.
	var namespace, name, uid, identityName, identityUID *string

	switch owner := owner.(type) {
	case CallerPrincipal:
		if err := validateServiceAccount(owner.Account); err != nil {
			return ActionRequest{}, err
		}
		if owner.ServiceAccountUID == "" {
			return ActionRequest{}, invalid("caller ServiceAccount UID is required")
		}
		namespace, name, uid = &owner.Account.Namespace, &owner.Account.Name, &owner.ServiceAccountUID

	case IdentityPrincipal:
		if err := owner.Identity.validate(); err != nil {
			return ActionRequest{}, invalid("%s", err)
		}
		identityUID = &owner.Identity.UID
		if owner.Identity.Name != "" {
			identityName = &owner.Identity.Name
		}

	default:
		panic(fmt.Sprintf("unknown owner %T", owner))
	}
	if admission.Vote != nil {
		if err := admission.Vote.Validate(); err != nil {
			return ActionRequest{}, err
		}
	}
	delegationActor, sessionID, connectionID, connectionGrantID, err := encodeAttribution(admission.Attribution)
	if err != nil {
		return ActionRequest{}, err
	}
	var executionProfile []byte
	if input.ExecutionProfile != nil {
		executionProfile, err = proto.Marshal(input.ExecutionProfile)
		if err != nil {
			return ActionRequest{}, fmt.Errorf("encode execution profile: %w", err)
		}
	}
	var view ActionRequest
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		at := now()
		params := sqlcdb.SubmitAccountParams{
			ID: admission.RequestID, IdempotencyKey: input.IdempotencyKey, ActionGroup: input.Action.Group, ActionName: input.Action.Name, Arguments: input.Arguments,
			Title: input.Title, Description: input.Description, CallerNamespace: namespace, CallerName: name, CallerUID: uid,
			CallerIdentityName: identityName, CallerIdentityUID: identityUID, CreatedAt: at,
			DelegationActorProto: delegationActor, ProvenanceSessionID: sessionID, ProvenanceConnectionID: connectionID, ProvenanceConnectionGrantID: connectionGrantID,
			RpcMethod: admission.RPCMethod, Profile: executionProfile, PresentationContract: admission.PresentationContract, PresentationBindingID: admission.PresentationBindingID,
		}
		q := sqlcdb.New(tx)
		var saved sqlcdb.ActionRequest
		var err error
		if identityUID != nil {
			saved, err = q.SubmitIdentity(ctx, sqlcdb.SubmitIdentityParams(params))
		} else {
			saved, err = q.SubmitAccount(ctx, params)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return &ConflictError{
				Reason:  ConflictIdempotencyKeyUsed,
				Message: "idempotency key already used by this caller; read that request by key instead of resubmitting",
			}
		}
		if err != nil {
			return err
		}
		row, err := decodeRequest(saved)
		if err != nil {
			return err
		}
		if err := appendEvent(ctx, tx, row, nil); err != nil {
			return err
		}
		if vote := admission.Vote; vote != nil {
			if _, err := recordDecision(ctx, tx, &row, at, decisionRecord{
				Verdict:        vote.Verdict,
				IdempotencyKey: "auto:" + row.ID.String(),
				Decider:        vote.Policy,
			}); err != nil {
				return err
			}
		}
		views, err := attach(ctx, tx, []requestRow{row})
		if err != nil {
			return err
		}
		view = views[0]
		return nil
	})
	return view, err
}

// ListFilter narrows List. Nil and empty fields do not filter.
type ListFilter struct {
	States         []action_servicepb.ActionState
	IdempotencyKey *string
	// Limit bounds the page; at least 1.
	Limit int
	// AfterID is the last request the reader already has: the page starts after it in newest-first order,
	// wherever it sits relative to the other filters.
	AfterID *uuid.UUID
	// Cursor is the next cursor of the previous page. At most one of AfterID and Cursor is set.
	Cursor *string
}

// List returns the requests the reader may see, newest first, and the cursor of the next page, which is nil on the
// last page. A caller sees its own; an operator and a service reader see every owner's.
func (s *Store) List(ctx context.Context, principal ReadPrincipal, filter ListFilter) ([]ActionRequest, *string, error) {
	scope, err := visibleRequests(principal, filter.States)
	if err != nil {
		return nil, nil, err
	}
	if filter.AfterID != nil && filter.Cursor != nil {
		return nil, nil, invalid("after_id and cursor are mutually exclusive")
	}
	return s.requestPage(ctx, filter.Limit, filter.Cursor, func(tx *sql.Tx, after *pagePosition) ([]sqlcdb.ActionRequest, error) {
		if filter.AfterID != nil {
			anchor, err := readable(ctx, tx, *filter.AfterID, principal)
			if err != nil {
				return nil, err
			}
			after = &pagePosition{At: anchor.CreatedAt, ID: anchor.ID}
		}
		params := sqlcdb.ListRequestsParams{
			Unrestricted: scope.Unrestricted, Namespace: scope.Namespace, Account: scope.Account, IdentityUID: scope.IdentityUID,
			States: scope.States, KeyFilter: filter.IdempotencyKey, PageSize: int64(filter.Limit) + 1,
		}
		if after != nil {
			params.CursorAt, params.CursorID = &after.At, &after.ID
		}
		return sqlcdb.New(tx).ListRequests(ctx, params)
	}, func(r requestRow) time.Time { return r.CreatedAt })
}

// Query narrows the requests a reader may see. Its nil fields select every request.
type Query struct {
	States []action_servicepb.ActionState
	// Group selects one ActionGroup; Name, which needs Group, one of its Actions.
	Group, Name *string
	// CreatedSince is inclusive and CreatedBefore exclusive.
	CreatedSince, CreatedBefore *time.Time
	// Limit bounds the page; at least 1.
	Limit int
	// Cursor is the next cursor of the previous page.
	Cursor *string
	// CallerIdentityUIDs selects the requests these Identity incarnations submitted; empty selects every caller.
	CallerIdentityUIDs []string
}

// RequestSummary is what Query reads of a request: no arguments, Decision or Execution.
type RequestSummary struct {
	ID                   uuid.UUID
	Action               ActionIdentity
	Title                string
	Description          *string
	State                action_servicepb.ActionState
	CreatedAt, UpdatedAt time.Time
	// ExecutionProfileID is nil for an unprofiled Action.
	ExecutionProfileID *string
	// CallerIdentityUID is nil for a request a ServiceAccount submitted.
	CallerIdentityUID *string
}

// Query returns the requests the reader may see that match query, newest first, and the cursor of the next page,
// which is nil on the last page. A reader of only its own requests that names another Identity fails
// ErrPermissionDenied.
func (s *Store) Query(ctx context.Context, principal ReadPrincipal, query Query) ([]RequestSummary, *string, error) {
	scope, err := visibleRequests(principal, query.States)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case query.Limit < 1:
		return nil, nil, invalid("limit must be at least 1")
	case query.Name != nil && query.Group == nil:
		return nil, nil, invalid("name needs group")
	}
	for _, uid := range query.CallerIdentityUIDs {
		if !scope.Unrestricted && (scope.IdentityUID == nil || uid != *scope.IdentityUID) {
			return nil, nil, fmt.Errorf("%w: Identity %q's requests", ErrPermissionDenied, uid)
		}
	}
	params := sqlcdb.QueryRequestsParams{
		Unrestricted: scope.Unrestricted, Namespace: scope.Namespace, Account: scope.Account, IdentityUID: scope.IdentityUID,
		States: scope.States, CallerIdentityUids: query.CallerIdentityUIDs, ActionGroup: query.Group, ActionName: query.Name,
		CreatedSince: query.CreatedSince, CreatedBefore: query.CreatedBefore, PageSize: int64(query.Limit) + 1,
	}
	if params.CallerIdentityUids == nil {
		params.CallerIdentityUids = []string{}
	}
	if query.Cursor != nil {
		after, err := decodeCursor(*query.Cursor)
		if err != nil {
			return nil, nil, err
		}
		params.CursorAt, params.CursorID = &after.At, &after.ID
	}
	var rows []sqlcdb.QueryRequestsRow
	if err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err = sqlcdb.New(tx).QueryRequests(ctx, params)
		return err
	}); err != nil {
		return nil, nil, err
	}
	var next *string
	if len(rows) > query.Limit {
		rows = rows[:query.Limit]
		last := rows[query.Limit-1]
		token := encodeCursor(pagePosition{At: last.CreatedAt.UTC(), ID: last.ID})
		next = &token
	}
	summaries := make([]RequestSummary, len(rows))
	for i, row := range rows {
		summary := RequestSummary{
			ID: row.ID, Action: ActionIdentity{Group: row.ActionGroup, Name: row.ActionName}, Title: row.Title,
			Description: row.Description, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(),
			CallerIdentityUID: row.CallerIdentityUID,
		}
		if summary.State, err = storedRequestState(row.ID, row.State); err != nil {
			return nil, nil, err
		}
		profile, err := storedProfile(row.ID, row.ExecutionProfileProto)
		if err != nil {
			return nil, nil, err
		}
		if profile != nil {
			summary.ExecutionProfileID = &profile.Id
		}
		summaries[i] = summary
	}
	return summaries, next, nil
}

// Versions returns the version of each request the reader may see in one of states, or in any state when states is
// empty. Every visible change to a request advances its version, so a watch compares them to find what changed.
func (s *Store) Versions(ctx context.Context, principal ReadPrincipal, states []action_servicepb.ActionState) (map[uuid.UUID]int64, error) {
	scope, err := visibleRequests(principal, states)
	if err != nil {
		return nil, err
	}
	rows, err := sqlcdb.New(s.db).Versions(ctx, scope)
	if err != nil {
		return nil, err
	}
	versions := make(map[uuid.UUID]int64, len(rows))
	for _, row := range rows {
		versions[row.ID] = row.Version
	}
	return versions, nil
}

// Find returns the requests among ids that the reader may see, in no particular order; the others are left out.
func (s *Store) Find(ctx context.Context, principal ReadPrincipal, ids []uuid.UUID) ([]ActionRequest, error) {
	var requests []ActionRequest
	err := s.read(ctx, func(tx *sql.Tx) error {
		scope := readScope(principal)
		rows, err := decodeRequests(sqlcdb.New(tx).FindRequests(ctx, sqlcdb.FindRequestsParams{
			Unrestricted: scope.Unrestricted,
			Namespace:    scope.Namespace,
			Account:      scope.Account,

			IdentityUID: scope.IdentityUID,
			Ids:         ids,
		}))
		if err != nil {
			return err
		}
		requests, err = attach(ctx, tx, rows)
		return err
	})
	return requests, err
}

func visibleRequests(principal ReadPrincipal, states []action_servicepb.ActionState) (sqlcdb.VersionsParams, error) {
	p := readScope(principal)
	p.States = make([]string, len(states))
	for i, state := range states {
		text, known := actionstate.Stored(state)
		if !known {
			return p, invalid("unknown state %q", state)
		}
		p.States[i] = text
	}
	return p, nil
}

// The zero scope matches no owner. Only privileged readers may omit ownership checks.
func readScope(principal ReadPrincipal) sqlcdb.VersionsParams {
	var p sqlcdb.VersionsParams
	switch principal := principal.(type) {
	case CallerPrincipal:
		p.Namespace, p.Account = &principal.Account.Namespace, &principal.Account.Name
	case IdentityPrincipal:
		if principal.Identity.UID != "" {
			p.IdentityUID = &principal.Identity.UID
		}
	case OperatorPrincipal, ServiceReaderPrincipal, ServiceSVIDReaderPrincipal:
		p.Unrestricted = true
	}
	return p
}

func decodeRequests(rows []sqlcdb.ActionRequest, err error) ([]requestRow, error) {
	if err != nil {
		return nil, err
	}
	requests := make([]requestRow, len(rows))
	for i, row := range rows {
		requests[i], err = decodeRequest(row)
		if err != nil {
			return nil, err
		}
	}
	return requests, nil
}

// HistoryPage selects a page of History.
type HistoryPage struct {
	Limit int
	// Cursor is the NextCursor of the previous page; nil starts at the newest.
	Cursor *string
	// ExcludeAutoAllowed leaves out requests a DecisionProvider allowed before filling the page.
	ExcludeAutoAllowed bool
}

// History returns the requests the reader may see that left the pending state, newest transition first, and the
// cursor of the next page, which is nil on the last.
func (s *Store) History(ctx context.Context, principal ReadPrincipal, page HistoryPage) ([]ActionRequest, *string, error) {
	scope := readScope(principal)
	return s.requestPage(ctx, page.Limit, page.Cursor, func(tx *sql.Tx, after *pagePosition) ([]sqlcdb.ActionRequest, error) {
		params := sqlcdb.HistoryParams{
			Unrestricted: scope.Unrestricted, Namespace: scope.Namespace, Account: scope.Account, IdentityUID: scope.IdentityUID,
			ExcludeAutoAllowed: page.ExcludeAutoAllowed, PageSize: int64(page.Limit) + 1,
		}
		if after != nil {
			params.CursorAt, params.CursorID = &after.At, &after.ID
		}
		return sqlcdb.New(tx).History(ctx, params)
	}, func(r requestRow) time.Time { return *r.HistoryAt })
}

func (s *Store) requestPage(ctx context.Context, limit int, cursor *string, fetch func(*sql.Tx, *pagePosition) ([]sqlcdb.ActionRequest, error), orderedAt func(requestRow) time.Time) ([]ActionRequest, *string, error) {
	if limit < 1 {
		return nil, nil, invalid("limit must be at least 1")
	}
	var after *pagePosition
	if cursor != nil {
		pos, err := decodeCursor(*cursor)
		if err != nil {
			return nil, nil, err
		}
		after = &pos
	}
	var requests []ActionRequest
	var next *string
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := decodeRequests(fetch(tx, after))
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			last := rows[limit-1]
			token := encodeCursor(pagePosition{At: orderedAt(last), ID: last.ID})
			next = &token
		}
		requests, err = attach(ctx, tx, rows)
		return err
	})
	return requests, next, err
}

// Get returns the request with the ID if the reader may see it.
func (s *Store) Get(ctx context.Context, id uuid.UUID, principal ReadPrincipal) (ActionRequest, error) {
	var request ActionRequest
	err := s.read(ctx, func(tx *sql.Tx) error {
		row, err := readable(ctx, tx, id, principal)
		if err != nil {
			return err
		}
		views, err := attach(ctx, tx, []requestRow{row})
		if err != nil {
			return err
		}
		request = views[0]
		return nil
	})
	return request, err
}

// EventsFilter narrows Events.
type EventsFilter struct {
	// AfterSequence is the last sequence the reader already has; polling it back returns nothing new.
	AfterSequence int64
	// Limit bounds the page; nil returns every Event.
	Limit *int
}

// Events returns the request's Events by sequence, if the reader may see the request.
func (s *Store) Events(ctx context.Context, id uuid.UUID, principal ReadPrincipal, filter EventsFilter) ([]Event, error) {
	if filter.AfterSequence < 0 || filter.Limit != nil && *filter.Limit < 1 {
		return nil, invalid("after_sequence must not be negative and limit must be at least 1")
	}
	var events []Event
	err := s.read(ctx, func(tx *sql.Tx) error {
		if _, err := readable(ctx, tx, id, principal); err != nil {
			return err
		}
		var limit int64
		if filter.Limit != nil {
			limit = int64(*filter.Limit)
		}
		rows, err := sqlcdb.New(tx).Events(ctx, id, filter.AfterSequence, limit)
		if err != nil {
			return err
		}
		for _, row := range rows {
			event := Event{Sequence: row.Sequence, At: row.At}
			state, actorProto := row.State, row.ActorProto
			var known bool
			event.State, known = actionstate.FromStored(state)
			event.At = event.At.UTC()
			if !known {
				return fmt.Errorf("event %s/%d has unknown state %q", id, event.Sequence, state)
			}
			if actorProto != nil {
				var err error
				if event.Actor, err = decodeStoredPrincipalProto(actorProto); err != nil {
					return fmt.Errorf("event %s/%d actor: %w", id, event.Sequence, err)
				}
			}
			events = append(events, event)
		}
		return nil
	})
	return events, err
}

// pagePosition is where a page of List or History ends.
type pagePosition struct {
	At time.Time
	ID uuid.UUID
}

// encodeCursor writes the position as unpadded URL-safe base64 of `["<ISO 8601 time>", "<id>"]`.
func encodeCursor(position pagePosition) string {
	layout := "2006-01-02T15:04:05-07:00"
	if position.At.Nanosecond() != 0 {
		layout = "2006-01-02T15:04:05.000000-07:00"
	}
	document := fmt.Sprintf(`["%s", "%s"]`, position.At.UTC().Format(layout), position.ID)
	return base64.RawURLEncoding.EncodeToString([]byte(document))
}

func decodeCursor(cursor string) (pagePosition, error) {
	if utf8.RuneCountInString(cursor) > 1024 {
		return pagePosition{}, invalid("invalid cursor")
	}
	document, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(cursor, "="))
	var parts []string
	if err == nil {
		err = json.Unmarshal(document, &parts)
	}
	if err != nil || len(parts) != 2 {
		return pagePosition{}, invalid("invalid cursor")
	}
	at, atErr := time.Parse(time.RFC3339Nano, parts[0])
	id, idErr := uuid.Parse(parts[1])
	if err := errors.Join(atErr, idErr); err != nil {
		return pagePosition{}, invalid("invalid cursor")
	}
	return pagePosition{At: at.UTC(), ID: id}, nil
}
