package transport

import "github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"

// result is the durable settlement of the request this failure ended.
func (f *Failure) result() *executorintent.Result {
	outcome, transportError := f.RemoteOutcome, f.TransportError
	switch f.Kind {
	case FailureTransport:
		outcome = executorintent.Outcome_OUTCOME_UNKNOWN
		if f.Cause != nil {
			transportError = f.Cause.Error()
		}
	case FailureEnvironment:
		outcome = executorintent.Outcome_OUTCOME_NOT_DISPATCHED
	}
	failure := &executorintent.Failure{
		Phase: f.Phase, RequestOutcome: f.RequestOutcome, EnvironmentState: f.EnvironmentState,
		CurrentIncarnationUid: f.CurrentIncarnationUID, TransportError: transportError,
	}
	if f.Output != nil {
		failure.Output = &executorintent.RetainedOutput{Retained: f.Output.RetainedBytes(), OmittedBytes: uint64(f.Output.OmittedBytes())}
	}
	return &executorintent.Result{Outcome: outcome, ExecutionSessionId: f.ExecutionSessionID, Detail: &executorintent.Result_Failure{Failure: failure}}
}
