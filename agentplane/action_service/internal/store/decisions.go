package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// decisionRecord is a Decision to record.
type decisionRecord struct {
	Verdict        Verdict
	IdempotencyKey string
	Decider        Decider
}

// recordDecision decides a pending request in the caller's transaction and reports whether it now awaits
// dispatch: an allow adds the one Execution and wakes the dispatchers.
func recordDecision(ctx context.Context, tx *sql.Tx, row *requestRow, at time.Time, decision decisionRecord) (bool, error) {
	var provider string
	var issuer, subject, decisionNote, reasonCode, reasonDescription *string
	var evidenceProto []byte
	switch decider := decision.Decider.(type) {
	case OperatorDecision:
		provider = operatorProvider
		issuer, subject = &decider.Operator.Issuer, &decider.Operator.Subject
		decisionNote = decider.DecisionNote
	case PolicyDecision:
		provider = policyProvider
		code, known := reasonCodeStored(decider.ReasonCode)
		if !known {
			return false, fmt.Errorf("policy Decision has no stored form for reason code %s", decider.ReasonCode)
		}
		reasonCode, reasonDescription = &code, decider.ReasonDescription
		if decider.Evidence != nil {
			encoded, err := encodePolicyEvidence(decider.Evidence)
			if err != nil {
				return false, err
			}
			if encoded != nil {
				evidenceProto = encoded
			}
		}
	default:
		return false, fmt.Errorf("decision has unknown decider %T", decider)
	}
	if err := sqlcdb.New(tx).InsertDecision(ctx, sqlcdb.InsertDecisionParams{
		ID:                  uuid.New(),
		RequestID:           row.ID,
		Verdict:             string(decision.Verdict),
		Provider:            provider,
		OperatorIssuer:      issuer,
		OperatorSubject:     subject,
		DecisionNote:        decisionNote,
		ReasonCode:          reasonCode,
		ReasonDescription:   reasonDescription,
		PolicyEvidenceProto: evidenceProto,
		IdempotencyKey:      decision.IdempotencyKey,
		DecidedAt:           at,
	}); err != nil {
		return false, err
	}
	state := action_servicepb.ActionState_ACTION_STATE_DENIED
	if decision.Verdict == VerdictAllow {
		state = action_servicepb.ActionState_ACTION_STATE_ALLOWED
	}
	if err := advance(ctx, tx, row, state, at, nil); err != nil {
		return false, err
	}
	if decision.Verdict != VerdictAllow {
		return false, nil
	}
	if err := sqlcdb.New(tx).CreateExecution(ctx, sqlcdb.CreateExecutionParams{
		ID:        uuid.New(),
		RequestID: row.ID,
		State:     string(ExecutionPendingDispatch),
		CreatedAt: at,
	}); err != nil {
		return false, err
	}
	return true, postgres.Notify(ctx, tx, DispatchChannel, "")
}

// Decide records an operator's Decision on a pending request and returns the request and whether it now awaits
// dispatch.
//
// The Decision key is idempotent per operator: a replay of the same verdict returns the request as it stands and
// does not dispatch again. A first Decision must name the request's current version.
func (s *Store) Decide(ctx context.Context, id uuid.UUID, input DecisionInput, operator OperatorPrincipal) (ActionRequest, bool, error) {
	if err := input.Validate(); err != nil {
		return ActionRequest{}, false, err
	}
	if err := operator.validate(); err != nil {
		return ActionRequest{}, false, err
	}
	var view ActionRequest
	var dispatch bool
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		row, err := getRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		prior, err := sqlcdb.New(tx).DecisionByKey(ctx, sqlcdb.DecisionByKeyParams{
			Provider:        operatorProvider,
			OperatorIssuer:  &operator.Issuer,
			OperatorSubject: &operator.Subject,
			IdempotencyKey:  input.IdempotencyKey,
		})
		switch {
		case err == nil:
			if prior.RequestID != id || Verdict(prior.Verdict) != input.Verdict {
				return &ConflictError{
					Reason:  ConflictDecisionKeyReused,
					Message: "decision idempotency key was already used for another decision",
				}
			}
			views, err := attach(ctx, tx, []requestRow{row})
			if err != nil {
				return err
			}
			view = views[0]
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if row.Version != input.ExpectedVersion {
			return &ConflictError{
				Reason: ConflictVersionChanged,
				Message: fmt.Sprintf("request changed: expected version %d, current version %d",
					input.ExpectedVersion, row.Version),
			}
		}
		if row.State != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING {
			return &ConflictError{
				Reason:  ConflictAlreadyDecided,
				Message: fmt.Sprintf("request was already decided; current state is %s", storedState(row.State)),
			}
		}
		if uid := row.ActingIdentityUID; uid != nil && input.Verdict == VerdictAllow {
			if input.CanApproveIdentity == nil {
				return ErrPermissionDenied
			}
			approved, err := input.CanApproveIdentity(*uid)
			if err != nil {
				return err
			}
			if !approved {
				return ErrPermissionDenied
			}
		}
		if dispatch, err = recordDecision(ctx, tx, &row, now(), decisionRecord{
			Verdict:        input.Verdict,
			IdempotencyKey: input.IdempotencyKey,
			Decider:        OperatorDecision{Operator: operator, DecisionNote: input.DecisionNote},
		}); err != nil {
			return err
		}
		views, err := attach(ctx, tx, []requestRow{row})
		if err != nil {
			return err
		}
		view = views[0]
		return nil
	})
	return view, dispatch, err
}
