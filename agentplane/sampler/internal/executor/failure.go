package executor

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"google.golang.org/protobuf/encoding/protojson"
)

// executionFailureRecord keeps native observations typed until they reach the model or the tool
// intent's evidence. RemoteOutcome describes the affected process; a RequestOutcome describes
// admission of this particular RPC and may differ for process/read.
type executionFailureRecord struct {
	message               string
	method                transport.Method
	phase                 string
	intentID              string
	processID             string
	executionSessionID    string
	afterSequence         *uint64
	remoteOutcome         executorintent.Outcome
	requestOutcome        *executorintent.Outcome
	automaticReplay       bool
	environmentState      executorpb.ExecutionEnvironmentFailure_State
	currentIncarnationUID string
	transportError        string
	output                *outputbuffer.Buffer
}

// failureJSON exports failures with proto field names, which the model and the tool evidence see.
var failureJSON = protojson.MarshalOptions{UseProtoNames: true}

// observation is the part of a failure shared by the model-facing rejection and the tool evidence.
// Transport errors and full output stay in the evidence.
func (f executionFailureRecord) observation() *executorintent.ExecutionFailure {
	return &executorintent.ExecutionFailure{
		Method: string(f.method), Phase: f.phase, IntentId: f.intentID, ProcessId: f.processID,
		ExecutionSessionId: f.executionSessionID, AfterSeq: f.afterSequence,
		RemoteOutcome: f.remoteOutcome, RequestOutcome: f.requestOutcome,
		AutomaticReplay: new(f.automaticReplay), EnvironmentState: f.environmentState,
		CurrentIncarnationUid: f.currentIncarnationUID,
	}
}

func (f executionFailureRecord) intentEvidence() *executorintent.ExecutionFailure {
	evidence := f.observation()
	evidence.TransportError = f.transportError
	if f.output != nil {
		evidence.Buffered = &executorintent.RetainedOutput{
			Retained: f.output.RetainedBytes(), OmittedBytes: uint64(f.output.OmittedBytes()),
		}
	}
	return evidence
}

func (f executionFailureRecord) toolEvidence() *executorintent.ExecutionFailure {
	evidence := f.intentEvidence()
	evidence.Message = f.message
	evidence.ObservedOutput = f.observedOutput()
	return evidence
}

// The pinned code-mode host accepts only a string for a rejected nested promise. Keep small
// observations machine-readable there; full output and cursors remain in the tool evidence.
func executionFailureMessage(f executionFailureRecord) (string, error) {
	if f.message == "" {
		f.message = "execution request failed before dispatch"
	}
	failure := f.observation()
	failure.Message = f.message
	failure.ObservedOutput = f.observedOutput()
	if failure.ObservedOutput == nil && failure.EnvironmentState == executorpb.ExecutionEnvironmentFailure_STATE_UNSPECIFIED && failure.CurrentIncarnationUid == "" {
		return failure.Message, nil
	}
	encoded, err := failureJSON.Marshal(failure)
	return string(encoded), err
}

// executionFailureProjection belongs to the model-tool boundary. Raw intent evidence
// stays in transport; this projection also carries the process settlement facts.
func executionFailureProjection(failure *transport.Failure) executionFailureRecord {
	record := executionFailureRecord{
		message: failure.Error(), method: failure.Method, phase: failure.Phase,
		intentID: failure.IntentID, processID: failure.ProcessID,
		executionSessionID: failure.ExecutionSessionID, afterSequence: failure.AfterSequence,
		remoteOutcome: failure.RemoteOutcome, requestOutcome: failure.RequestOutcome,
		automaticReplay:       failure.AutomaticReplay,
		environmentState:      failure.EnvironmentState,
		currentIncarnationUID: failure.CurrentIncarnationUID, transportError: failure.TransportError,
		output: failure.Output,
	}
	switch failure.Kind {
	case transport.FailureTransport:
		record.remoteOutcome = executorintent.Outcome_OUTCOME_UNKNOWN
		record.transportError = failure.Cause.Error()
	case transport.FailureNotDispatched:
		record.phase = "connection"
		record.transportError = failure.Cause.Error()
		record.requestOutcome = new(executorintent.Outcome_OUTCOME_NOT_DISPATCHED)
	}
	return record
}

func (f executionFailureRecord) observedOutput() *executorintent.ObservedOutput {
	output := f.output
	if f.method != transport.MethodProcessRead || output == nil || output.TotalBytes() == 0 {
		return nil
	}
	retained := output.RetainedBytes()
	const shownBytes = 8 * 1024
	head, tail := retained, []byte(nil)
	if len(retained) > shownBytes {
		head = retained[:shownBytes/2]
		tail = retained[len(retained)-shownBytes/2:]
	}
	displayOmitted := len(retained) - len(head) - len(tail)
	text := tooloutput.LossyUTF8(head)
	if displayOmitted > 0 || output.OmittedBytes() > 0 {
		text += fmt.Sprintf("\n... %d retained bytes not shown; %d earlier bytes omitted ...\n", displayOmitted, output.OmittedBytes())
	}
	text += tooloutput.LossyUTF8(tail)
	return &executorintent.ObservedOutput{
		Text: text, Encoding: "utf8_lossy", RetainedBytes: uint32(len(retained)), OmittedBytes: uint32(output.OmittedBytes()),
		DisplayOmittedBytes: uint32(displayOmitted), ShownHeadBytes: uint32(len(head)), ShownTailBytes: uint32(len(tail)),
		Truncated: displayOmitted > 0 || output.OmittedBytes() > 0,
	}
}
