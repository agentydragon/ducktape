package admin

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/watchhealth"
)

// InferenceReadinessService is the Pod readiness verdict for the embedded inference endpoint.
// It deliberately does not include Egress decision-history writes.
const InferenceReadinessService = "inference"

// Readiness is the health service's readiness verdict: what the proxy's gates and GetHealth rest on,
// read at the moment of the Check.
func Readiness(index Index, history HistoryHealth) func(context.Context) bool {
	return func(context.Context) bool { return readyOf(index.Status(), history.Health().Available) }
}

// InferenceReadiness is the endpoint's readiness verdict: policy is available and the embedded
// inference service is ready. Egress decision-history availability remains a separate verdict.
func InferenceReadiness(index Index, inferenceReady func() bool) func(context.Context) bool {
	return func(context.Context) bool {
		return index.Status().Available && inferenceReady != nil && inferenceReady()
	}
}

// readyOf is the readiness rule over one snapshot: policy the watches can vouch for, and admission
// writes the history writer acknowledges. Liveness is the process answering, which rests on neither.
func readyOf(index watchhealth.Status, writes *bool) bool {
	return index.Available && writeAcknowledged(writes)
}

// writeAcknowledged is whether the decision writer has reported an outcome; having attempted no write
// is not the same as a write having succeeded.
func writeAcknowledged(available *bool) bool { return available != nil && *available }
