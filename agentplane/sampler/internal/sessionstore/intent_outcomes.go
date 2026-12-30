package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"google.golang.org/protobuf/proto"
)

// rejectedResult is the result of a pending cell, sampling or compaction intent that a known failure settles.
func rejectedResult(kind IntentKind, rejection *intentrecord.Rejection) (proto.Message, error) {
	switch kind {
	case IntentCell:
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Rejected{Rejected: rejection}}, nil
	case IntentSampling, IntentCompaction:
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Rejected{Rejected: rejection}}, nil
	default:
		return nil, fmt.Errorf("a %s intent cannot be rejected", kind)
	}
}

// abandonedResult is the result of an intent of kind whose host was lost. Only a provider attempt records why its
// retry is suppressed.
func abandonedResult(kind IntentKind, suppression ProviderRetrySuppression) (proto.Message, error) {
	abandoned := &intentrecord.Abandoned{}
	switch kind {
	case IntentExecutor:
		return &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_UNKNOWN, Detail: &executorintent.Result_Abandoned{Abandoned: &executorintent.Abandoned{}}}, nil
	case IntentTool:
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Abandoned{Abandoned: abandoned}}, nil
	case IntentInterruptProcess:
		return &intentrecord.ProcessInterruptResult{Outcome: &intentrecord.ProcessInterruptResult_Abandoned{Abandoned: abandoned}}, nil
	case IntentCell:
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Abandoned{Abandoned: abandoned}}, nil
	case IntentSampling, IntentCompaction:
		provider := &intentrecord.ProviderAbandoned{}
		if suppression != "" {
			value, ok := retrySuppressions[suppression]
			if !ok {
				return nil, fmt.Errorf("unknown provider retry suppression %q", suppression)
			}
			provider.RetrySuppression = value
		}
		if suppression == ProviderRetrySuppressionHostLoss {
			provider.FailureReason = hostLossProviderFailureReason
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Abandoned{Abandoned: provider}}, nil
	default:
		return nil, fmt.Errorf("a %s intent cannot be abandoned", kind)
	}
}

// interruptedResult is the result of an unresolved intent of kind that a user interrupt ends, other than the turn's
// pending intent.
func interruptedResult(kind IntentKind) (proto.Message, error) {
	interrupted := &intentrecord.Interrupted{}
	switch kind {
	case IntentExecutor:
		return &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_UNKNOWN, Detail: &executorintent.Result_Interrupted{Interrupted: &executorintent.Interrupted{}}}, nil
	case IntentTool:
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Interrupted{Interrupted: interrupted}}, nil
	case IntentInterruptProcess:
		return &intentrecord.ProcessInterruptResult{Outcome: &intentrecord.ProcessInterruptResult_Interrupted{Interrupted: interrupted}}, nil
	case IntentCell:
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Interrupted{Interrupted: interrupted}}, nil
	case IntentSampling, IntentCompaction:
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Interrupted{Interrupted: interrupted}}, nil
	default:
		return nil, fmt.Errorf("a %s intent cannot be interrupted", kind)
	}
}

// setIntentResult replaces the result of a cell or interrupt intent, settled or not.
func setIntentResult(ctx context.Context, tx *sql.Tx, intentID string, result proto.Message) error {
	wire, err := proto.Marshal(result)
	if err != nil {
		return err
	}
	return sqlcdb.New(tx).SetIntentResult(ctx, wire, intentID)
}

// intentOutcome is what recovery reads from a settled intent's result, whichever form it is stored in.
type intentOutcome struct {
	rejected bool
	// dispatched is a rejection's report of whether its work was dispatched; nil when it does not say.
	dispatched *bool
	reason     string
	// cleanupComplete is set when an interrupt settled the intent: whether the interrupted work stopped.
	cleanupComplete *bool
}

// outcome decodes the intent's result; nil while unresolved.
func (intent *Intent) outcome() (*intentOutcome, error) {
	switch {
	case intent.resultProto != nil:
		return protoOutcome(intent.Kind, intent.resultProto)
	case intent.resultJSON != nil:
		var result struct {
			Status          IntentResultStatus `json:"status"`
			Dispatched      *bool              `json:"dispatched"`
			Reason          string             `json:"reason"`
			CleanupComplete *bool              `json:"cleanup_complete"`
		}
		if err := json.Unmarshal(intent.resultJSON, &result); err != nil {
			return nil, err
		}
		return &intentOutcome{
			rejected: result.Status == IntentResultRejected, dispatched: result.Dispatched, reason: result.Reason,
			cleanupComplete: result.CleanupComplete,
		}, nil
	default:
		return nil, nil
	}
}

func protoOutcome(kind IntentKind, wire []byte) (*intentOutcome, error) {
	var rejection *intentrecord.Rejection
	var interrupt *intentrecord.InterruptResult
	switch kind {
	case IntentCell:
		result := &intentrecord.CellResult{}
		if err := proto.Unmarshal(wire, result); err != nil {
			return nil, fmt.Errorf("decode stored cell result: %w", err)
		}
		rejection, interrupt = result.GetRejected(), result.GetInterrupted().GetTurn()
	case IntentSampling, IntentCompaction:
		result := &intentrecord.ProviderResult{}
		if err := proto.Unmarshal(wire, result); err != nil {
			return nil, fmt.Errorf("decode stored provider result: %w", err)
		}
		rejection, interrupt = result.GetRejected(), result.GetInterrupted().GetTurn()
	case IntentInterrupt:
		interrupt = &intentrecord.InterruptResult{}
		if err := proto.Unmarshal(wire, interrupt); err != nil {
			return nil, fmt.Errorf("decode stored interrupt result: %w", err)
		}
	default:
		return nil, fmt.Errorf("no outcome is read from a %s intent", kind)
	}
	outcome := &intentOutcome{}
	if rejection != nil {
		outcome.rejected = true
		if failure := rejection.GetFailure(); failure != nil {
			outcome.dispatched, outcome.reason = failure.Dispatched, failure.Reason
		}
	}
	if interrupt != nil {
		outcome.cleanupComplete = new(interrupt.CleanupComplete)
	}
	return outcome, nil
}
