package proxy

import "github.com/agentydragon/ducktape/agentplane/egress/diagnostics"

func egressRefusal(reason string) string {
	return diagnostics.Encode(diagnostics.Refusal{Source: diagnostics.Egress, Reason: reason})
}
