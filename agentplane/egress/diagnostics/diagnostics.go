// Package diagnostics defines the egress proxy's CONNECT refusal headers.
package diagnostics

const (
	DecisionHeader = "X-Agentplane-Egress"
	DetailHeader   = "X-Agentplane-Egress-Detail"
	SidecarHeader  = "X-Agentplane-Egress-Sidecar"

	PolicyCheck              = "policy-check"
	DestinationResolution    = "destination-resolution"
	AdmissionOrIdentityCheck = "admission-or-identity-check"
	IdentityCheck            = "identity-check"
	DestinationConnect       = "destination-connect"
	ClientHandoff            = "client-handoff"

	Unavailable        = "unavailable"
	Failed             = "failed"
	ConnectionRefused  = "connection-refused"
	TimedOut           = "timed-out"
	Canceled           = "canceled"
	NetworkUnreachable = "network-unreachable"
)

// Detail formats the central proxy's bounded, non-sensitive failure categories.
func Detail(stage, cause string) string { return "stage=" + stage + "; cause=" + cause }
