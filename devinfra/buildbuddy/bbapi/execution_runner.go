package main

import (
	"fmt"
	"strings"
	"time"

	executionpb "github.com/buildbuddy-io/buildbuddy/proto/execution_stats"
	fcpb "github.com/buildbuddy-io/buildbuddy/proto/firecracker"
	repb "github.com/buildbuddy-io/buildbuddy/proto/remote_execution"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// executionRunner is the runner and recycling metadata BuildBuddy attaches to an
// inlined ExecuteResponse; GetExecution omits it unless inline_execute_response is set.
type executionRunner struct {
	vm  *fcpb.VMMetadata                        // nil unless Firecracker
	aux *executionpb.ExecutionAuxiliaryMetadata // nil when the executor attached none
}

func runnerMetadata(ex *executionpb.Execution) (executionRunner, error) {
	var r executionRunner
	for _, a := range ex.GetExecuteResponse().GetResult().GetExecutionMetadata().GetAuxiliaryMetadata() {
		switch {
		case a.MessageIs(&fcpb.VMMetadata{}):
			r.vm = &fcpb.VMMetadata{}
			if err := a.UnmarshalTo(r.vm); err != nil {
				return r, fmt.Errorf("execution %s: %w", ex.GetExecutionId(), err)
			}
		case a.MessageIs(&executionpb.ExecutionAuxiliaryMetadata{}):
			r.aux = &executionpb.ExecutionAuxiliaryMetadata{}
			if err := a.UnmarshalTo(r.aux); err != nil {
				return r, fmt.Errorf("execution %s: %w", ex.GetExecutionId(), err)
			}
		}
	}
	return r, nil
}

// summary is a one-line runner verdict: warm (resumed snapshot or reused runner),
// cold, or "-" when the executor reported nothing (cache hits, aborted tasks).
func (r executionRunner) summary(md *repb.ExecutedActionMetadata) string {
	var parts []string
	switch {
	case r.vm != nil && r.vm.GetLastExecutedTask() != nil:
		age := md.GetExecutionStartTimestamp().AsTime().Sub(r.vm.GetLastExecutedTask().GetCompletedTimestamp().AsTime())
		parts = append(parts, "warm", "snap="+shortDuration(age))
	case r.vm != nil:
		parts = append(parts, "cold")
		if r.vm.GetSavedLocalSnapshot() {
			parts = append(parts, "saved-local")
		}
	case r.aux.GetIsolationType() == "firecracker":
		// Firecracker runners report task_number 1 regardless; only VMMetadata tells.
	case r.aux.GetRunnerMetadata().GetTaskNumber() > 1:
		parts = append(parts, fmt.Sprintf("warm task=%d", r.aux.GetRunnerMetadata().GetTaskNumber()))
	case r.aux.GetRunnerMetadata().GetTaskNumber() == 1:
		parts = append(parts, "cold task=1")
	}
	if h := r.aux.GetExecutorHostname(); h != "" {
		parts = append(parts, "host="+h)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}

// phases renders the worker clocks: queue (scheduler), setup (worker start to
// command start, including input fetch), fetch, exec and upload.
func phases(md *repb.ExecutedActionMetadata) string {
	span := func(from, to *timestamppb.Timestamp) string {
		if from.GetSeconds() <= 0 || to.GetSeconds() <= 0 {
			return "?"
		}
		return shortDuration(to.AsTime().Sub(from.AsTime()))
	}
	return fmt.Sprintf("queue=%s setup=%s fetch=%s exec=%s upload=%s",
		span(md.GetQueuedTimestamp(), md.GetWorkerStartTimestamp()),
		span(md.GetWorkerStartTimestamp(), md.GetExecutionStartTimestamp()),
		span(md.GetInputFetchStartTimestamp(), md.GetInputFetchCompletedTimestamp()),
		span(md.GetExecutionStartTimestamp(), md.GetExecutionCompletedTimestamp()),
		span(md.GetOutputUploadStartTimestamp(), md.GetOutputUploadCompletedTimestamp()))
}

func shortDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%.1fd", d.Hours()/24)
	case d >= time.Hour:
		return fmt.Sprintf("%.1fh", d.Hours())
	case d >= time.Minute:
		return fmt.Sprintf("%.1fm", d.Minutes())
	default:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
}
