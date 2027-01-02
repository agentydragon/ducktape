package mcpserver

import (
	"encoding/json"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
)

// The views below are what the tools answer: the core's records under the tool schemas' snake_case names and
// lower-case enum values. Free-form values (arguments, schemas) stay structpb values, which marshal
// themselves; an Execution's error is its ProtoJSON.

var defaultReceiptFields = []string{"id", "state", "version", "created_at", "updated_at", "execution_profile"}

// shown is a field include_fields selects: one left unselected is omitted, and one selected but absent reads null.
type shown[T any] struct {
	value T
	ok    bool
}

func show[T any](value T) shown[T] { return shown[T]{value: value, ok: true} }

func (s shown[T]) IsZero() bool { return !s.ok }

func (s shown[T]) MarshalJSON() ([]byte, error) { return json.Marshal(s.value) }

type receipt struct {
	ID               shown[uuid.UUID]             `json:"id,omitzero"`
	State            shown[string]                `json:"state,omitzero"`
	Version          shown[int64]                 `json:"version,omitzero"`
	CreatedAt        shown[time.Time]             `json:"created_at,omitzero"`
	UpdatedAt        shown[time.Time]             `json:"updated_at,omitzero"`
	Input            shown[requestInput]          `json:"input,omitzero"`
	Caller           shown[serviceAccount]        `json:"caller,omitzero"`
	CallerUID        shown[*string]               `json:"caller_uid,omitzero"`
	Decision         shown[*decision]             `json:"decision,omitzero"`
	Execution        shown[*execution]            `json:"execution,omitzero"`
	ExecutionProfile shown[*executionProfileView] `json:"execution_profile,omitzero"`
}

type requestInput struct {
	IdempotencyKey     string           `json:"idempotency_key"`
	Action             actionIdentity   `json:"action"`
	Arguments          *structpb.Struct `json:"arguments"`
	Title              string           `json:"title"`
	Description        *string          `json:"description"`
	ExecutionProfileID *string          `json:"execution_profile_id"`
}

type serviceAccount struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type operator struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// decision has exactly one of Operator and Policy.
type decision struct {
	ID             uuid.UUID         `json:"id"`
	Verdict        string            `json:"verdict"`
	Operator       *operatorDecision `json:"operator"`
	Policy         *policyDecision   `json:"policy"`
	IdempotencyKey string            `json:"idempotency_key"`
	DecidedAt      time.Time         `json:"decided_at"`
}

type operatorDecision struct {
	Operator     operator `json:"operator"`
	DecisionNote *string  `json:"decision_note"`
}

type policyDecision struct {
	ReasonCode        string          `json:"reason_code"`
	ReasonDescription *string         `json:"reason_description"`
	Evidence          *policyEvidence `json:"evidence"`
}

type policyEvidence struct {
	Bindings   []bindingEvidence   `json:"bindings"`
	PolicySets []policySetEvidence `json:"policy_sets"`
	Matched    matchedPolicy       `json:"matched"`
}

type bindingEvidence struct {
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	ResourceVersion string `json:"resource_version"`
}

type policySetEvidence struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
}

type matchedPolicy struct {
	Namespace  string             `json:"namespace"`
	PolicySet  string             `json:"policy_set"`
	Source     string             `json:"source"`
	Index      int32              `json:"index"`
	Type       string             `json:"type"`
	Repository *matchedRepository `json:"repository"`
}

type matchedRepository struct {
	Owner           string `json:"owner"`
	Repository      string `json:"repository"`
	ConfirmedPublic bool   `json:"confirmed_public"`
}

// execution is an Execution as a receipt reports it: never its result, which only the tool answer carries.
type execution struct {
	ID           uuid.UUID       `json:"id"`
	State        string          `json:"state"`
	Error        json.RawMessage `json:"error"`
	CreatedAt    time.Time       `json:"created_at"`
	StartedAt    *time.Time      `json:"started_at"`
	CompletedAt  *time.Time      `json:"completed_at"`
	ReconciledAt *time.Time      `json:"reconciled_at"`
}

type viewDecoder struct {
	actionresult.Decoder
}

func (d *viewDecoder) result(view any) (*mcp.CallToolResult, error) {
	if d.Err() != nil {
		return nil, d.Err()
	}
	return actionresult.StructuredResult(view)
}

func (d *viewDecoder) time(at *timestamppb.Timestamp) time.Time {
	if at == nil {
		d.Fail("core answered without a required timestamp")
		return time.Time{}
	}
	return at.AsTime()
}

func (d *viewDecoder) optionalTime(at *timestamppb.Timestamp) *time.Time {
	if at == nil {
		return nil
	}
	value := d.time(at)
	return &value
}

func accountView(account *identitypb.ServiceAccount) serviceAccount {
	return serviceAccount{Namespace: account.GetNamespace(), Name: account.GetName()}
}

// object is a free-form object the contract always carries, as an empty one when the core left it out.
func object(value *structpb.Struct) *structpb.Struct {
	if value == nil {
		return &structpb.Struct{}
	}
	return value
}

// receiptView is a request's receipt with only the named fields.
func (d *viewDecoder) receiptView(request *pb.ActionRequest, fields []string) receipt {
	var view receipt
	for _, field := range fields {
		switch field {
		case "id":
			view.ID = show(d.UUID(request.GetId()))
		case "state":
			view.State = show(d.State(request.GetState()))
		case "version":
			view.Version = show(request.GetVersion())
		case "created_at":
			view.CreatedAt = show(d.time(request.GetCreatedAt()))
		case "updated_at":
			view.UpdatedAt = show(d.time(request.GetUpdatedAt()))
		case "input":
			var profileID *string
			if profile := request.GetExecutionProfile(); profile != nil {
				profileID = &profile.Id
			}
			view.Input = show(requestInput{
				IdempotencyKey:     request.GetIdempotencyKey(),
				Action:             actionIdentity{Group: request.GetAction().GetGroup(), Name: request.GetAction().GetName()},
				Arguments:          object(request.GetArguments()),
				Title:              request.GetTitle(),
				Description:        request.Description,
				ExecutionProfileID: profileID,
			})
		case "caller":
			view.Caller = show(accountView(request.GetCaller()))
		case "caller_uid":
			view.CallerUID = show(request.CallerUid)
		case "decision":
			view.Decision = show(d.decisionView(request.GetDecision()))
		case "execution":
			view.Execution = show(d.executionView(request.GetExecution()))
		case "execution_profile":
			var profile *executionProfileView
			if from := request.GetExecutionProfile(); from != nil {
				decoded := profileView(from)
				profile = &decoded
			}
			view.ExecutionProfile = show(profile)
		default:
			d.Fail("receipt field %q", field)
		}
	}
	return view
}

func (d *viewDecoder) decisionView(from *pb.Decision) *decision {
	if from == nil {
		return nil
	}
	view := &decision{
		ID:             d.UUID(from.GetId()),
		Verdict:        d.Enum(from.GetVerdict(), "VERDICT_"),
		IdempotencyKey: from.GetIdempotencyKey(),
		DecidedAt:      d.time(from.GetDecidedAt()),
	}
	switch decider := from.GetDecider().(type) {
	case *pb.Decision_Operator:
		by := decider.Operator.GetOperator()
		view.Operator = &operatorDecision{
			Operator:     operator{Issuer: by.GetIssuer(), Subject: by.GetSubject()},
			DecisionNote: decider.Operator.DecisionNote,
		}
	case *pb.Decision_Policy:
		view.Policy = &policyDecision{
			ReasonCode:        d.Enum(decider.Policy.GetReasonCode(), "REASON_CODE_"),
			ReasonDescription: decider.Policy.ReasonDescription,
			Evidence:          d.evidenceView(decider.Policy.GetEvidence()),
		}
	default:
		d.Fail("core answered decision %s without a decider", from.GetId())
	}
	return view
}

func (d *viewDecoder) evidenceView(from *pb.PolicyEvidence) *policyEvidence {
	if from == nil {
		return nil
	}
	view := &policyEvidence{
		Bindings:   make([]bindingEvidence, 0, len(from.GetBindings())),
		PolicySets: make([]policySetEvidence, 0, len(from.GetPolicySets())),
	}
	for _, binding := range from.GetBindings() {
		view.Bindings = append(view.Bindings, bindingEvidence{
			Namespace:       binding.GetNamespace(),
			Name:            binding.GetName(),
			ResourceVersion: binding.GetResourceVersion(),
		})
	}
	for _, set := range from.GetPolicySets() {
		view.PolicySets = append(view.PolicySets, policySetEvidence{
			Namespace:  set.GetNamespace(),
			Name:       set.GetName(),
			Generation: set.GetGeneration(),
		})
	}
	matched := from.GetMatched()
	view.Matched = matchedPolicy{
		Namespace: matched.GetNamespace(),
		PolicySet: matched.GetPolicySet(),
		Source:    d.Enum(matched.GetSource(), "POLICY_SOURCE_"),
		Index:     matched.GetIndex(),
		Type:      d.Enum(matched.GetType(), "POLICY_KIND_"),
	}
	if repository := matched.GetRepository(); repository != nil {
		view.Matched.Repository = &matchedRepository{
			Owner:           repository.GetOwner(),
			Repository:      repository.GetRepository(),
			ConfirmedPublic: repository.GetConfirmedPublic(),
		}
	}
	return view
}

func (d *viewDecoder) executionView(from *pb.Execution) *execution {
	if from == nil {
		return nil
	}
	return &execution{
		ID:           d.UUID(from.GetId()),
		State:        d.Enum(from.GetState(), "EXECUTION_STATE_"),
		Error:        d.ExecutionError(from.GetError()),
		CreatedAt:    d.time(from.GetCreatedAt()),
		StartedAt:    d.optionalTime(from.GetStartedAt()),
		CompletedAt:  d.optionalTime(from.GetCompletedAt()),
		ReconciledAt: d.optionalTime(from.GetReconciledAt()),
	}
}
