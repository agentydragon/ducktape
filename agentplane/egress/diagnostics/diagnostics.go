// Package diagnostics defines the egress proxy's CONNECT refusal headers.
package diagnostics

import "encoding/json"

const (
	DecisionHeader = "X-Agentplane-Egress"
	DetailHeader   = "X-Agentplane-Egress-Detail"
	SidecarHeader  = "X-Agentplane-Egress-Sidecar"
	ReasonMarker   = "reason="
	DeniedMarker   = "denied; " + ReasonMarker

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
	HostUnresolved     = "host-unresolved"
)

// ConnectDetail is the JSON schema for the central proxy's CONNECT failure header.
// Stage and Cause are bounded, non-sensitive categories; unknown values are reserved for future use.
type ConnectDetail struct {
	Stage string `json:"stage"`
	Cause string `json:"cause"`
}

// EncodeDetail serializes the two string fields, which cannot fail JSON marshaling.
func EncodeDetail(stage, cause string) string {
	encoded, err := json.Marshal(ConnectDetail{Stage: stage, Cause: cause})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}
