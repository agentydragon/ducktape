// Package diagnostics defines the egress proxy's refusal header.
package diagnostics

import "encoding/json"

const (
	Header  = "X-Agentplane-Egress"
	Egress  = "egress"
	Sidecar = "sidecar"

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

// Refusal is the JSON diagnostic sent by an egress proxy or its sidecar.
// Stage and Cause are optional, bounded categories, and unknown values are reserved for future use.
type Refusal struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	Stage  string `json:"stage,omitempty"`
	Cause  string `json:"cause,omitempty"`
}

// Encode serializes the string-only diagnostic, which cannot fail JSON marshaling.
func Encode(value Refusal) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}
