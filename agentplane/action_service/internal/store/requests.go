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

	"github.com/agentydragon/ducktape/agentplane/action_service/actionresult"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionstate"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type rowScanner interface{ Scan(...any) error }

const requestColumns = `id, idempotency_key, action_group, action_name, arguments, title, description, caller_namespace, caller_name, caller_uid,
	caller_identity_name, caller_identity_uid, state, version, created_at, updated_at, history_at,
	delegation_actor_proto, provenance_session_id, provenance_connection_id, provenance_connection_grant_id, execution_profile, presentation_contract, presentation_binding_id`

// requestRow is a request with the position in history its first non-pending Event gave it.
type requestRow struct {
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
func jsonParam(document json.RawMessage) any {
	if document == nil {
		return nil
	}
	return string(document)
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

func encodeAttribution(attribution *DelegationAttribution) (any, any, any, any, error) {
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
	var sessionID, connectionID, connectionGrantID any
	switch provenance := attribution.Provenance.(type) {
	case SessionProvenance:
		sessionID = provenance.SessionID
	case ConnectionProvenance:
		connectionID, connectionGrantID = provenance.ConnectionID, provenance.GrantID
	}
	return actor, sessionID, connectionID, connectionGrantID, nil
}

func decodeAttribution(actorProto []byte, sessionID, connectionID, connectionGrantID uuid.NullUUID) (*DelegationAttribution, error) {
	if actorProto == nil && !sessionID.Valid && !connectionID.Valid && !connectionGrantID.Valid {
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
	case sessionID.Valid && !connectionID.Valid && !connectionGrantID.Valid:
		attribution.Provenance = SessionProvenance{SessionID: sessionID.UUID}
	case !sessionID.Valid && connectionID.Valid && connectionGrantID.Valid:
		attribution.Provenance = ConnectionProvenance{ConnectionID: connectionID.UUID, GrantID: connectionGrantID.UUID}
	default:
		return nil, fmt.Errorf("delegation attribution needs a Session ID or a Connection and grant ID")
	}
	if err := validateAttribution(attribution); err != nil {
		return nil, err
	}
	return attribution, nil
}

func scanRequest(row rowScanner) (requestRow, error) {
	var r requestRow
	var arguments []byte
	var callerNamespace, callerName, callerUID, identityName, identityUID sql.NullString
	var delegationActor, executionProfileJSON []byte
	var sessionID, connectionID, connectionGrantID uuid.NullUUID
	var state string
	if err := row.Scan(&r.ID, &r.IdempotencyKey, &r.Action.Group, &r.Action.Name, &arguments, &r.Title, &r.Description, &callerNamespace,
		&callerName, &callerUID, &identityName, &identityUID, &state, &r.Version, &r.CreatedAt, &r.UpdatedAt, &r.HistoryAt,
		&delegationActor, &sessionID, &connectionID, &connectionGrantID, &executionProfileJSON, &r.PresentationContract, &r.PresentationBindingID); err != nil {
		return requestRow{}, err
	}
	switch {
	case callerNamespace.Valid && callerName.Valid:
		caller := ServiceAccountCaller{Account: ServiceAccount{Namespace: callerNamespace.String, Name: callerName.String}}
		if callerUID.Valid {
			uid := callerUID.String
			caller.UID = &uid
		}
		r.Caller = caller
	case identityName.Valid && identityUID.Valid:
		r.Caller = IdentityCaller{Identity: Identity{Name: identityName.String, UID: identityUID.String}}
	default:
		r.Caller = UnknownCaller{}
	}
	var err error
	if r.Attribution, err = decodeAttribution(delegationActor, sessionID, connectionID, connectionGrantID); err != nil {
		return requestRow{}, fmt.Errorf("request %s attribution: %w", r.ID, err)
	}
	if profileJSON := jsonValue(executionProfileJSON); profileJSON != nil {
		var profile executionprofile.Profile
		if err := json.Unmarshal(profileJSON, &profile); err != nil {
			return requestRow{}, fmt.Errorf("request %s execution profile: %w", r.ID, err)
		}
		if err := validateExecutionProfile(profile, false); err != nil {
			return requestRow{}, fmt.Errorf("request %s execution profile: %w", r.ID, err)
		}
		if !profile.Mode.Known() {
			profile.Mode = executionprofile.Unknown
		}
		r.ExecutionProfile = &profile
	}
	if err := r.Action.Validate(); err != nil {
		return requestRow{}, fmt.Errorf("request %s typed Action identity: %w", r.ID, err)
	}
	r.Arguments = arguments
	var known bool
	r.State, known = actionstate.FromStored(state)
	if !known {
		return requestRow{}, fmt.Errorf("request %s has unknown state %q", r.ID, state)
	}
	r.CreatedAt, r.UpdatedAt, r.HistoryAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC(), utc(r.HistoryAt)
	return r, nil
}

// getRequest is the request with the ID, locked for update when lock is set, or ErrNotFound.
func getRequest(ctx context.Context, q querier, id uuid.UUID, lock bool) (requestRow, error) {
	query := `SELECT ` + requestColumns + ` FROM action_request WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	row, err := scanRequest(q.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return requestRow{}, ErrNotFound
	}
	return row, err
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
func readable(ctx context.Context, q querier, id uuid.UUID, principal ReadPrincipal) (requestRow, error) {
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
func attach(ctx context.Context, q querier, rows []requestRow) ([]ActionRequest, error) {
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

func loadDecisions(ctx context.Context, q querier, ids []uuid.UUID) (map[uuid.UUID]*Decision, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT request_id, id, verdict, provider, operator_issuer, operator_subject, decision_note, reason_code,
			reason_description, policy_evidence_proto, idempotency_key, decided_at
		FROM action_decision WHERE request_id = ANY($1::uuid[])`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	decisions := map[uuid.UUID]*Decision{}
	for rows.Next() {
		var requestID uuid.UUID
		var decision Decision
		var verdict, provider string
		var issuer, subject, decisionNote, reasonCode, reasonDescription *string
		var evidence []byte
		if err := rows.Scan(&requestID, &decision.ID, &verdict, &provider, &issuer, &subject,
			&decisionNote, &reasonCode, &reasonDescription, &evidence,
			&decision.IdempotencyKey, &decision.DecidedAt); err != nil {
			return nil, err
		}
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
	return decisions, rows.Err()
}

func loadExecutions(ctx context.Context, q querier, ids []uuid.UUID) (map[uuid.UUID]*Execution, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT request_id, id, state, result, result_proto, result_field, error, created_at, started_at, completed_at, reconciled_at
		FROM action_execution WHERE request_id = ANY($1::uuid[])`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	executions := map[uuid.UUID]*Execution{}
	for rows.Next() {
		var requestID uuid.UUID
		var execution Execution
		var state string
		var result, failure, encoded []byte
		var field sql.NullString
		if err := rows.Scan(&requestID, &execution.ID, &state, &result, &encoded, &field, &failure, &execution.CreatedAt,
			&execution.StartedAt, &execution.CompletedAt, &execution.ReconciledAt); err != nil {
			return nil, err
		}
		execution.State = ExecutionState(state)
		if !execution.State.valid() {
			return nil, fmt.Errorf("execution %s has unknown state %q", execution.ID, state)
		}
		execution.Result = jsonValue(result)
		if encoded != nil {
			execution.Result, err = actionresult.RenderRPCResult(encoded, field.String)
			if err != nil {
				return nil, fmt.Errorf("execution %s result: %w", execution.ID, err)
			}
		}
		if execution.Error, err = decodeExecutionError(failure); err != nil {
			return nil, fmt.Errorf("execution %s: %w", execution.ID, err)
		}
		execution.CreatedAt = execution.CreatedAt.UTC()
		execution.StartedAt, execution.CompletedAt, execution.ReconciledAt =
			utc(execution.StartedAt), utc(execution.CompletedAt), utc(execution.ReconciledAt)
		executions[requestID] = &execution
	}
	return executions, rows.Err()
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
	if _, err := tx.ExecContext(ctx,
		`UPDATE action_request SET state = $2, version = $3, updated_at = $4, history_at = $5 WHERE id = $1`,
		row.ID, storedState(state), row.Version, at, row.HistoryAt); err != nil {
		return err
	}
	return appendEvent(ctx, tx, *row, actor)
}

// appendEvent records the request's current version and state, and wakes whoever follows the request.
func appendEvent(ctx context.Context, tx *sql.Tx, row requestRow, actor Principal) error {
	var actorProto any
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
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO action_event (request_id, sequence, state, at, actor_proto)
			VALUES ($1, $2, $3, $4, $5)`,
		row.ID, row.Version, storedState(row.State), row.UpdatedAt, actorProto); err != nil {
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
	var conflict string
	switch owner := owner.(type) {
	case CallerPrincipal:
		if err := validateServiceAccount(owner.Account); err != nil {
			return ActionRequest{}, err
		}
		if owner.ServiceAccountUID == "" {
			return ActionRequest{}, invalid("caller ServiceAccount UID is required")
		}
		namespace, name, uid = &owner.Account.Namespace, &owner.Account.Name, &owner.ServiceAccountUID
		conflict = "caller_namespace, caller_name, idempotency_key"
	case IdentityPrincipal:
		if err := owner.Identity.validate(); err != nil {
			return ActionRequest{}, invalid("%s", err)
		}
		identityName, identityUID = &owner.Identity.Name, &owner.Identity.UID
		conflict = "caller_identity_name, caller_identity_uid, idempotency_key"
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
	var executionProfileJSON any
	if input.ExecutionProfile != nil {
		document, err := json.Marshal(input.ExecutionProfile)
		if err != nil {
			return ActionRequest{}, fmt.Errorf("encode execution profile: %w", err)
		}
		executionProfileJSON = string(document)
	}
	var view ActionRequest
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		at := now()
		row, err := scanRequest(tx.QueryRowContext(ctx, `
			INSERT INTO action_request (id, idempotency_key, action_group, action_name, arguments, title,
				description, caller_namespace, caller_name, caller_uid, caller_identity_name, caller_identity_uid,
				state, version, created_at, updated_at, delegation_actor_proto, provenance_session_id,
				provenance_connection_id, provenance_connection_grant_id, execution_profile, presentation_contract, presentation_binding_id)
			VALUES ($1, $2, $3, $4, $5::json, $6, $7, $8, $9, $10, $11, $12, 'decision_pending', 1, $13, $13,
				$14, $15, $16, $17, $18::json, $19, $20)
			ON CONFLICT (`+conflict+`) DO NOTHING
			RETURNING `+requestColumns,
			admission.RequestID, input.IdempotencyKey, input.Action.Group, input.Action.Name, string(input.Arguments),
			input.Title, input.Description, namespace, name, uid, identityName, identityUID, at,
			delegationActor, sessionID, connectionID, connectionGrantID, executionProfileJSON, admission.PresentationContract, admission.PresentationBindingID))
		if errors.Is(err, sql.ErrNoRows) {
			return &ConflictError{
				Reason:  ConflictIdempotencyKeyUsed,
				Message: "idempotency key already used by this caller; read that request by key instead of resubmitting",
			}
		}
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
	var q query
	conditions, err := q.visibleRequests(principal, filter.States)
	if err != nil {
		return nil, nil, err
	}
	if filter.Limit < 1 {
		return nil, nil, invalid("limit must be at least 1")
	}
	if filter.AfterID != nil && filter.Cursor != nil {
		return nil, nil, invalid("after_id and cursor are mutually exclusive")
	}
	var after *pagePosition
	if filter.Cursor != nil {
		position, err := decodeCursor(*filter.Cursor)
		if err != nil {
			return nil, nil, err
		}
		after = &position
	}
	var requests []ActionRequest
	var next *string
	err = s.read(ctx, func(tx *sql.Tx) error {
		if filter.IdempotencyKey != nil {
			conditions = append(conditions, "idempotency_key = "+q.arg(*filter.IdempotencyKey))
		}
		if filter.AfterID != nil {
			anchor, err := readable(ctx, tx, *filter.AfterID, principal)
			if err != nil {
				return err
			}
			after = &pagePosition{At: anchor.CreatedAt, ID: anchor.ID}
		}
		if after != nil {
			conditions = append(conditions, "(created_at, id) < ("+q.arg(after.At)+", "+q.arg(after.ID)+")")
		}
		statement := `SELECT ` + requestColumns + ` FROM action_request` + where(conditions) +
			` ORDER BY created_at DESC, id DESC LIMIT ` + q.arg(filter.Limit+1)
		rows, err := scanRequests(ctx, tx, statement, q.args...)
		if err != nil {
			return err
		}
		if len(rows) > filter.Limit {
			rows = rows[:filter.Limit]
			last := rows[len(rows)-1]
			cursor := encodeCursor(pagePosition{At: last.CreatedAt, ID: last.ID})
			next = &cursor
		}
		requests, err = attach(ctx, tx, rows)
		return err
	})
	return requests, next, err
}

// Versions returns the version of each request the reader may see in one of states, or in any state when states is
// empty. Every visible change to a request advances its version, so a watch compares them to find what changed.
func (s *Store) Versions(ctx context.Context, principal ReadPrincipal, states []action_servicepb.ActionState) (map[uuid.UUID]int64, error) {
	var q query
	conditions, err := q.visibleRequests(principal, states)
	if err != nil {
		return nil, err
	}
	return postgres.QueryVersions(ctx, s.db, `SELECT id, version FROM action_request`+where(conditions), q.args...)
}

// Find returns the requests among ids that the reader may see, in no particular order; the others are left out.
func (s *Store) Find(ctx context.Context, principal ReadPrincipal, ids []uuid.UUID) ([]ActionRequest, error) {
	var requests []ActionRequest
	err := s.read(ctx, func(tx *sql.Tx) error {
		var q query
		conditions := append(q.readableBy(principal), "id = ANY("+q.arg(pq.Array(ids))+"::uuid[])")
		rows, err := scanRequests(ctx, tx, `SELECT `+requestColumns+` FROM action_request`+where(conditions), q.args...)
		if err != nil {
			return err
		}
		requests, err = attach(ctx, tx, rows)
		return err
	})
	return requests, err
}

// query collects the parameters of a statement built from conditions.
type query struct{ args []any }

// arg numbers a value as the next placeholder; calls evaluate left to right, so a condition keeps its order.
func (q *query) arg(value any) string {
	q.args = append(q.args, value)
	return fmt.Sprintf("$%d", len(q.args))
}

// visibleRequests keeps the list and the watch's version scan on the same set of requests.
func (q *query) visibleRequests(principal ReadPrincipal, states []action_servicepb.ActionState) ([]string, error) {
	conditions := q.readableBy(principal)
	if len(states) == 0 {
		return conditions, nil
	}
	values := make(pq.StringArray, len(states))
	for i, state := range states {
		text, known := actionstate.Stored(state)
		if !known {
			return nil, invalid("unknown state %q", state)
		}
		values[i] = text
	}
	return append(conditions, "state = ANY("+q.arg(values)+")"), nil
}

// readableBy is the condition mayBeReadBy applies: a ServiceAccount reads requests by namespace/name, an Identity by
// incarnation, an operator and a service reader every owner's. Caller UID is provenance and does not change a
// ServiceAccount's ownership scope.
func (q *query) readableBy(principal ReadPrincipal) []string {
	switch principal := principal.(type) {
	case CallerPrincipal:
		return []string{"caller_namespace = " + q.arg(principal.Account.Namespace) + " AND caller_name = " + q.arg(principal.Account.Name)}
	case IdentityPrincipal:
		return []string{"caller_identity_name = " + q.arg(principal.Identity.Name) + " AND caller_identity_uid = " + q.arg(principal.Identity.UID)}
	case OperatorPrincipal, ServiceReaderPrincipal, ServiceSVIDReaderPrincipal:
		return nil
	default:
		return []string{"FALSE"}
	}
}

func where(conditions []string) string {
	if len(conditions) == 0 {
		return ""
	}
	return ` WHERE ` + strings.Join(conditions, ` AND `)
}

func scanRequests(ctx context.Context, q querier, query string, args ...any) ([]requestRow, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var requests []requestRow
	for rows.Next() {
		row, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, row)
	}
	return requests, rows.Err()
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
	if page.Limit < 1 {
		return nil, nil, invalid("limit must be at least 1")
	}
	var after *pagePosition
	if page.Cursor != nil {
		position, err := decodeCursor(*page.Cursor)
		if err != nil {
			return nil, nil, err
		}
		after = &position
	}
	var requests []ActionRequest
	var next *string
	err := s.read(ctx, func(tx *sql.Tx) error {
		var q query
		conditions := append(q.readableBy(principal), "history_at IS NOT NULL")
		if page.ExcludeAutoAllowed {
			conditions = append(conditions, `NOT EXISTS (SELECT 1 FROM action_decision d WHERE d.request_id = action_request.id
				AND d.verdict = 'allow' AND d.operator_issuer IS NULL)`)
		}
		if after != nil {
			conditions = append(conditions, "(history_at, id) < ("+q.arg(after.At)+", "+q.arg(after.ID)+")")
		}
		statement := `SELECT ` + requestColumns + ` FROM action_request` + where(conditions) +
			` ORDER BY history_at DESC, id DESC LIMIT ` + q.arg(page.Limit+1)
		rows, err := scanRequests(ctx, tx, statement, q.args...)
		if err != nil {
			return err
		}
		if len(rows) > page.Limit {
			rows = rows[:page.Limit]
			last := rows[len(rows)-1]
			cursor := encodeCursor(pagePosition{At: *last.HistoryAt, ID: last.ID})
			next = &cursor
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
		query := `SELECT sequence, state, at, actor_proto FROM action_event WHERE request_id = $1 AND sequence > $2
			ORDER BY sequence`
		args := []any{id, filter.AfterSequence}
		if filter.Limit != nil {
			query += ` LIMIT $3`
			args = append(args, *filter.Limit)
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var event Event
			var state string
			var actorProto []byte
			if err := rows.Scan(&event.Sequence, &state, &event.At, &actorProto); err != nil {
				return err
			}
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
		return rows.Err()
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
