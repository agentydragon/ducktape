package store

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/google/uuid"
)

// ServiceAccount is comparable so ownership checks use namespace/name values, not protobuf pointer identity.
type ServiceAccount struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// ActionIdentity names an Action by its group and name. It is stored in the typed
// `action_request.action_group` and `action_request.action_name` columns.
type ActionIdentity struct {
	Group string `json:"group"`
	Name  string `json:"name"`
}

// ReadPrincipal is who reads requests: an Owner reads its own, an OperatorPrincipal and a ServiceReaderPrincipal
// read every owner's.
type ReadPrincipal interface{ isReadPrincipal() }

// Principal is an authenticated caller or operator. A protobuf Principal records its identity on an event.
type Principal interface {
	ReadPrincipal
	isPrincipal()
}

// Owner is a workload that submits, reads and cancels its own requests: a CallerPrincipal or an IdentityPrincipal.
type Owner interface {
	Principal
	isOwner()
}

// Identity is one incarnation of an Identity in the policy namespace.
type Identity struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// IdentityPrincipal is a workload whose SVID named an Identity incarnation. It owns the requests it submits by the
// incarnation, not the name: a later Identity of the same name owns none of them, as it is granted none of the
// earlier one's bindings.
type IdentityPrincipal struct {
	Identity Identity `json:"identity"`
}

// CallerPrincipal is a workload that proved one ServiceAccount. The UID is authenticated provenance; Account remains
// the name-scoped handle used by existing policy and request ownership semantics.
type CallerPrincipal struct {
	Account           ServiceAccount `json:"account"`
	ServiceAccountUID string         `json:"service_account_uid"`
}

// OperatorPrincipal is the human behind the operator surface, as its issuer verified them.
type OperatorPrincipal struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// ServiceReaderPrincipal is an allowlisted workload that reads every owner's requests and changes none.
type ServiceReaderPrincipal struct {
	Account ServiceAccount
}

// ServiceSVIDReaderPrincipal is an exact service peer with read-only component authority.
type ServiceSVIDReaderPrincipal struct{ SPIFFEID string }

func (ServiceSVIDReaderPrincipal) isReadPrincipal() {}

func (CallerPrincipal) isReadPrincipal()        {}
func (IdentityPrincipal) isReadPrincipal()      {}
func (OperatorPrincipal) isReadPrincipal()      {}
func (ServiceReaderPrincipal) isReadPrincipal() {}
func (CallerPrincipal) isPrincipal()            {}
func (IdentityPrincipal) isPrincipal()          {}
func (OperatorPrincipal) isPrincipal()          {}
func (CallerPrincipal) isOwner()                {}
func (IdentityPrincipal) isOwner()              {}

// Caller is who submitted a request, as its row records it: a ServiceAccountCaller, an IdentityCaller, or an
// UnknownCaller.
type Caller interface{ isCaller() }

// ServiceAccountCaller is a request a ServiceAccount submitted.
type ServiceAccountCaller struct {
	Account ServiceAccount
	// UID is the verified ServiceAccount UID at admission. Nil means the admitting writer did not record it; it is
	// unknown and must not be reconstructed from a currently existing account with the same name.
	UID *string
}

// IdentityCaller is a request an Identity incarnation submitted.
type IdentityCaller struct{ Identity Identity }

// UnknownCaller is a request a newer release recorded for a kind of caller this one does not know. It is no
// caller's to read or cancel, and no executor runs as it.
type UnknownCaller struct{}

func (ServiceAccountCaller) isCaller() {}
func (IdentityCaller) isCaller()       {}
func (UnknownCaller) isCaller()        {}

// ExecutionState is where an Execution is. It is stored as text.
type ExecutionState string

const (
	ExecutionPendingDispatch ExecutionState = "pending_dispatch"
	ExecutionDispatching     ExecutionState = "dispatching"
	ExecutionRunning         ExecutionState = "running"
	ExecutionSucceeded       ExecutionState = "succeeded"
	ExecutionFailed          ExecutionState = "failed"
	ExecutionCancelled       ExecutionState = "cancelled"
	ExecutionUnknown         ExecutionState = "execution_unknown"
)

var executionStates = []ExecutionState{
	ExecutionPendingDispatch, ExecutionDispatching, ExecutionRunning, ExecutionSucceeded, ExecutionFailed,
	ExecutionCancelled, ExecutionUnknown,
}

// Verdict is what a Decision says. It is stored as text.
type Verdict string

const (
	VerdictAllow Verdict = "allow"
	VerdictDeny  Verdict = "deny"
)

// PolicyKind is the type of a policy a Decision matched.
type PolicyKind string

const (
	PolicyExactActions               PolicyKind = "exact_actions"
	PolicyArgumentSchema             PolicyKind = "argument_schema"
	PolicyGitHubRepository           PolicyKind = "github_repository"
	PolicyGitHubPublicRepository     PolicyKind = "github_public_repository"
	PolicyHomeAssistantEntityControl PolicyKind = "home_assistant_entity_control"
)

var policyKinds = []PolicyKind{
	PolicyExactActions, PolicyArgumentSchema, PolicyGitHubRepository, PolicyGitHubPublicRepository,
	PolicyHomeAssistantEntityControl,
}

// PolicySourceRules is the only list of a PolicySet a matched policy sits in.
const PolicySourceRules = "rules"

// PolicyEvidence is what a policy-set Decision evaluated, as the objects stood at admission. It is stored as a
// protobuf in `action_decision.policy_evidence_proto`.
type PolicyEvidence struct {
	Bindings   []BindingEvidence   `json:"bindings"`
	PolicySets []PolicySetEvidence `json:"policy_sets"`
	Matched    MatchedPolicy       `json:"matched"`
}

type BindingEvidence struct {
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	ResourceVersion string `json:"resource_version"`
}

type PolicySetEvidence struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
}

// MatchedPolicy is the leaf policy that produced the Decision.
type MatchedPolicy struct {
	Namespace string     `json:"namespace"`
	PolicySet string     `json:"policy_set"`
	Source    string     `json:"source"`
	Index     int64      `json:"index"`
	Type      PolicyKind `json:"type"`
	// Repository is set by the GitHub policy kinds.
	Repository *MatchedRepository `json:"repository"`
}

type MatchedRepository struct {
	Owner      string `json:"owner"`
	Repository string `json:"repository"`
	// ConfirmedPublic is whether an unauthenticated GitHub lookup confirmed the repository public at admission.
	ConfirmedPublic bool `json:"confirmed_public"`
}

// ActionRequestInput is the envelope a caller submits.
type ActionRequestInput struct {
	IdempotencyKey string
	Action         ActionIdentity
	// ExecutionProfile is nil for legacy Actions and a non-secret snapshot for profiled Actions.
	ExecutionProfile *ExecutionProfile
	// Arguments is a JSON object.
	Arguments   json.RawMessage
	Title       string
	Description *string
}

// ExecutionProfileMode is the server-side principal context a request selected.
type ExecutionProfileMode string

const (
	ExecutionProfileCallerIdentity ExecutionProfileMode = "caller_identity"
	ExecutionProfileActionService  ExecutionProfileMode = "action_service"
)

// ExecutionProfile is the non-secret snapshot of the selected profile. It is stored with the request so pending work
// keeps the principal and approval semantics admitted for it.
type ExecutionProfile struct {
	ID                       string               `json:"id"`
	Mode                     ExecutionProfileMode `json:"mode"`
	Title                    string               `json:"title"`
	Description              string               `json:"description"`
	PrincipalDescription     string               `json:"principal_description"`
	AuthorizationBasis       string               `json:"authorization_basis"`
	RequiresOperatorDecision bool                 `json:"requires_operator_decision"`
}

func (p ExecutionProfile) validate() error {
	if err := validateKey("execution profile ID", p.ID); err != nil {
		return err
	}
	if p.Mode != ExecutionProfileCallerIdentity && p.Mode != ExecutionProfileActionService {
		return invalid("unknown execution profile mode %q", p.Mode)
	}
	for field, value := range map[string]string{
		"profile title": p.Title, "profile description": p.Description,
		"profile principal description": p.PrincipalDescription, "profile authorization basis": p.AuthorizationBasis,
	} {
		if value == "" {
			return invalid("%s is required", field)
		}
	}
	return nil
}

// ProviderVote is the decisive outcome of admission's policy evaluation.
type ProviderVote struct {
	Verdict Verdict
	Policy  PolicyDecision
}

// Admission is what admission settled about a submission before the store sees it.
type Admission struct {
	// RequestID is the ID the request is stored under.
	RequestID uuid.UUID
	// Attribution records the authenticated actor and its typed audit correlation when another component delegated
	// this request. It does not change Caller, ownership or idempotency.
	Attribution *DelegationAttribution
	// Vote commits a Decision with the insert, so the request is never visible as pending. Nil leaves the
	// Decision to a human.
	Vote *ProviderVote
}

// DelegationAttribution separates the authenticated delegating component from the effective request caller.
type DelegationAttribution struct {
	Actor      action_servicepb.DelegatingActor
	Provenance DelegationProvenance
}

type DelegationProvenance interface {
	delegationProvenance()
}

type SessionProvenance struct {
	SessionID uuid.UUID
}

func (SessionProvenance) delegationProvenance() {}

type ConnectionProvenance struct {
	ConnectionID uuid.UUID
	GrantID      uuid.UUID
}

func (ConnectionProvenance) delegationProvenance() {}

// DecisionInput is a human Decision on a pending request.
type DecisionInput struct {
	Verdict Verdict
	// ExpectedVersion is the version of the request the operator decided on.
	ExpectedVersion int64
	IdempotencyKey  string
	DecisionNote    *string
}

// ActionRequest is a request as it is read back. Every reader sees the same one.
type ActionRequest struct {
	ID             uuid.UUID
	IdempotencyKey string
	Action         ActionIdentity
	// ExecutionProfile is nil for legacy Actions and otherwise pins the selected authority context.
	ExecutionProfile *ExecutionProfile
	// Arguments is a JSON object, as submitted.
	Arguments   json.RawMessage
	Title       string
	Description *string
	Caller      Caller
	Attribution *DelegationAttribution
	State       action_servicepb.ActionState
	// Version counts the request's transitions from 1; an Event's sequence is the version it records.
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
	Decision  *Decision
	Execution *Execution
}

// Decision is the one verdict on a request.
type Decision struct {
	ID             uuid.UUID
	Verdict        Verdict
	Decider        Decider
	IdempotencyKey string
	DecidedAt      time.Time
}

// Decider is who decided: an OperatorDecision or a PolicyDecision.
type Decider interface{ isDecider() }

// OperatorDecision is a Decision an operator made.
type OperatorDecision struct {
	Operator     OperatorPrincipal
	DecisionNote *string
}

// PolicyDecision is a Decision the caller's Action policy objects made at admission.
type PolicyDecision struct {
	ReasonCode        action_servicepb.PolicyDecision_ReasonCode
	ReasonDescription *string
	// Evidence is nil only on rows recorded without it.
	Evidence *PolicyEvidence
}

func (OperatorDecision) isDecider() {}
func (PolicyDecision) isDecider()   {}

// Execution is the one attempt to run an allowed request.
type Execution struct {
	ID    uuid.UUID
	State ExecutionState
	// Result is any JSON value; nil when there is none.
	Result json.RawMessage
	// Error is nil when there is none.
	Error        *action_servicepb.ExecutionError
	CreatedAt    time.Time
	StartedAt    *time.Time
	CompletedAt  *time.Time
	ReconciledAt *time.Time
}

// Event is one transition of a request.
type Event struct {
	Sequence int64
	State    action_servicepb.ActionState
	At       time.Time
	// Actor is the cancellation author; nil for every other transition.
	Actor *action_servicepb.Principal
}

// CancellationOutcome is what cancelling a request did.
type CancellationOutcome string

const (
	OutcomeCancelled        CancellationOutcome = "cancelled"
	OutcomeAlreadyCancelled CancellationOutcome = "already_cancelled"
	OutcomeAlreadyFinished  CancellationOutcome = "already_finished"
	OutcomeTooLate          CancellationOutcome = "too_late"
)

type CancellationResult struct {
	Outcome CancellationOutcome
	Request ActionRequest
}

// Lease is the bearer that proves which dispatch attempt owns an Execution: the executor and the token granted
// at claim time.
type Lease struct {
	ExecutorID string
	Token      uuid.UUID
}

// ExecutionClaim is the dispatch attempt ClaimExecution reserved: the only one the Execution gets.
type ExecutionClaim struct {
	RequestID uuid.UUID
	Lease
}

// ExecutionRequest is the payload handed to the one executor dispatch, as stored.
type ExecutionRequest struct {
	RequestID uuid.UUID
	// ExecutionID is the UUID of the durable action_execution row, not its lease token.
	ExecutionID      uuid.UUID
	Action           ActionIdentity
	ExecutionProfile *ExecutionProfile
	// Arguments is a JSON object.
	Arguments json.RawMessage
	Caller    Caller
}

// ExecutionOutcome is the terminal outcome an executor delivers.
type ExecutionOutcome struct {
	// State is succeeded, failed, cancelled or execution_unknown.
	State ExecutionState
	// Result is any JSON value; nil or JSON null for none.
	Result json.RawMessage
	// Error is nil for none.
	Error *action_servicepb.ExecutionError
}

// terminalActionStates is the state of a request whose Execution ended in the key.
var terminalActionStates = map[ExecutionState]action_servicepb.ActionState{
	ExecutionSucceeded: action_servicepb.ActionState_ACTION_STATE_SUCCEEDED,
	ExecutionFailed:    action_servicepb.ActionState_ACTION_STATE_FAILED,
	ExecutionCancelled: action_servicepb.ActionState_ACTION_STATE_CANCELLED,
	ExecutionUnknown:   action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN,
}

// unknownOutcomeError is the `action_execution.error` of an Execution whose outcome could not be observed.
func unknownOutcomeError(reason action_servicepb.ExecutionErrorKind) string {
	document, err := encodeExecutionError(&action_servicepb.ExecutionError{Kind: reason, Message: "dispatch outcome unknown; not replayed"})
	if err != nil {
		panic(err)
	}
	return string(document)
}

var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// invalid is ErrInvalid with the bound or pattern a value breaks.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// bounded checks a string's length in characters, as Pydantic counts them.
func bounded(field, value string, minLength, maxLength int) error {
	if length := utf8.RuneCountInString(value); length < minLength || length > maxLength {
		return invalid("%s must be %d to %d characters, not %d", field, minLength, maxLength, length)
	}
	return nil
}

func validateServiceAccount(a ServiceAccount) error {
	if err := a.validate(); err != nil {
		return invalid("%s", err)
	}
	return nil
}

// Validate checks the group and name have the stored form: lowercase letters, digits, `_` and `-`, starting with a
// letter, 1 to 200 characters.
func (a ActionIdentity) Validate() error {
	if err := validateKey("group", a.Group); err != nil {
		return err
	}
	return validateKey("name", a.Name)
}

func validateKey(field, value string) error {
	if err := bounded(field, value, 1, 200); err != nil {
		return err
	}
	if !keyPattern.MatchString(value) {
		return invalid("%s must match %s", field, keyPattern)
	}
	return nil
}

func (p OperatorPrincipal) validate() error {
	if p.Issuer == "" || p.Subject == "" {
		return invalid("an operator needs an issuer and a subject")
	}
	return nil
}

func (e PolicyEvidence) validate() error {
	if e.Matched.Source != PolicySourceRules {
		return invalid("policy source must be %q", PolicySourceRules)
	}
	if !slices.Contains(policyKinds, e.Matched.Type) {
		return invalid("unknown policy kind %q", e.Matched.Type)
	}
	if e.Matched.Index < 0 {
		return invalid("policy index must not be negative")
	}
	return nil
}

func (s ExecutionState) valid() bool { return slices.Contains(executionStates, s) }
func (v Verdict) valid() bool        { return v == VerdictAllow || v == VerdictDeny }

// isObject reports whether data is a JSON object.
func isObject(data json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(data, &object) == nil && object != nil
}

func (i ActionRequestInput) Validate() error {
	if err := bounded("idempotency_key", i.IdempotencyKey, 1, 200); err != nil {
		return err
	}
	if err := bounded("title", i.Title, 1, 60); err != nil {
		return err
	}
	if i.Description != nil {
		if err := bounded("description", *i.Description, 0, 250); err != nil {
			return err
		}
	}
	if !isObject(i.Arguments) {
		return invalid("arguments must be a JSON object")
	}
	if i.ExecutionProfile != nil {
		if err := i.ExecutionProfile.validate(); err != nil {
			return err
		}
	}
	return i.Action.Validate()
}

func (i DecisionInput) Validate() error {
	if !i.Verdict.valid() {
		return invalid("unknown verdict %q", i.Verdict)
	}
	if i.ExpectedVersion < 1 {
		return invalid("expected_version must be at least 1")
	}
	if err := bounded("idempotency_key", i.IdempotencyKey, 1, 200); err != nil {
		return err
	}
	if i.DecisionNote != nil {
		return bounded("decision_note", *i.DecisionNote, 0, 2000)
	}
	return nil
}

func (o ExecutionOutcome) Validate() error {
	if _, terminal := terminalActionStates[o.State]; !terminal {
		return invalid("an executor returns a terminal state, not %q", o.State)
	}
	if o.Result != nil && !json.Valid(o.Result) {
		return invalid("result must be a JSON value")
	}
	return validateExecutionError(o.Error)
}

func (v ProviderVote) Validate() error {
	if !v.Verdict.valid() {
		return invalid("a vote that decides is allow or deny, not %q", v.Verdict)
	}
	if _, known := reasonCodeStored(v.Policy.ReasonCode); !known {
		return invalid("a vote names a known reason code, not %s", v.Policy.ReasonCode)
	}
	if v.Policy.ReasonDescription != nil {
		if err := bounded("reason_description", *v.Policy.ReasonDescription, 0, 500); err != nil {
			return err
		}
	}
	if v.Policy.Evidence != nil {
		return v.Policy.Evidence.validate()
	}
	return nil
}
